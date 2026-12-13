package tui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/garage"
	"garage-tui/internal/poller"
	"garage-tui/internal/tui/nav"
	"garage-tui/internal/tui/screens"
)

// eventLogErrMax bounds how much of an error's text goes into a single
// event-log line. Found live: Garage returning a 400 with an embedded
// AWS-docs URL (a rejected bucket name) produced a multi-line blob that
// lipgloss word-wrapped across the whole event-log panel — the exact bug
// TruncateErr was already written for on the NODES screen, just not
// applied here too. See screens.TruncateErr's doc comment for the same
// reasoning in more detail.
const eventLogErrMax = 90

// snapshotMsg carries a completed poll result. There is no separate
// "error" message type: poller.Snapshot already carries per-node and
// cluster-wide errors as data (see poller.go), so a failed poll is just a
// Snapshot whose error fields are set — Update never has to choose between
// "replace the model" and "the model is now an error," which is exactly
// what keeps a failed poll from ever blanking the screen.
type snapshotMsg poller.Snapshot

// tickMsg fires the next poll. Polling is poll -> wait interval -> poll
// (not a fixed-rate ticker running independently of fetch time) so a slow
// or hanging node can never cause overlapping poll cycles to pile up.
type tickMsg time.Time

// taggedMsg wraps a poll/tick message with the generation of the model
// that started it (see Model.gen).
type taggedMsg struct {
	gen uint64
	msg tea.Msg
}

func (m Model) Init() tea.Cmd {
	return m.pollCmd()
}

// pollCmd polls on the PHASE_4 §3.3 cadence: metrics and host stats
// every time, the admin API's status every 5 s, buckets/keys every 15 s.
func (m Model) pollCmd() tea.Cmd {
	return m.fetchCmd(poller.DefaultCadence.Due(time.Now(), m.lastStatusAt, m.lastListsAt))
}

// fullPollCmd fetches everything now: after a mutation the user expects
// the lists to reflect it straight away.
func (m Model) fullPollCmd() tea.Cmd { return m.fetchCmd(poller.All) }

func (m Model) fetchCmd(opts poller.Options) tea.Cmd {
	nodes, gen := m.nodes, m.gen
	return func() tea.Msg {
		snap := poller.FetchWith(context.Background(), nodes, opts)
		return taggedMsg{gen, snapshotMsg(snap)}
	}
}

func (m Model) tickCmd() tea.Cmd {
	gen := m.gen
	return tea.Tick(m.interval, func(t time.Time) tea.Msg { return taggedMsg{gen, tickMsg(t)} })
}

func (m Model) exitCmd() (tea.Model, tea.Cmd) {
	if m.embedded {
		return m, func() tea.Msg { return nav.BackMsg{} }
	}
	m.quitting = true
	return m, tea.Quit
}

func (m Model) switchTab(delta int, jump int) (tea.Model, tea.Cmd) {
	tabs := m.visibleTabs()
	idx := 0
	for i, t := range tabs {
		if t == m.activeTab {
			idx = i
		}
	}
	if jump >= 0 {
		if jump >= len(tabs) {
			return m, nil
		}
		idx = jump
	} else {
		idx = (idx + delta + len(tabs)) % len(tabs)
	}
	m.activeTab = tabs[idx]
	return m, clearScreenCmd
}

// clearScreenCmd forces a full repaint. Found live during Phase 2's M6
// pass: a specific sequence (a mutation growing one tab's content, a
// mutation growing another's, then several tab switches) left a stray
// row of hint text overlapping a panel's closing border — a diff-level
// staleness in Bubble Tea's own renderer, not app state (every
// verification against the real cluster showed correct underlying data
// throughout). Forcing a full clear on every tab switch is the fix: it's
// exactly the boundary where frame height changes across tabs, so paying
// a full-repaint cost there (rather than trying to reproduce and patch
// the exact internal diff bug in a very new rendering library) closes it
// at the one place it was ever observed.
var clearScreenCmd tea.Cmd = func() tea.Msg { return tea.ClearScreen() }

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case taggedMsg:
		if msg.gen != m.gen {
			return m, nil // from a replaced model: drop it
		}
		return m.Update(msg.msg)

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		// Dialog capture-first (docs/plans/PHASE_2_GARAGE_INSTALLER.md §4): while a
		// confirm or secret-reveal dialog is open, it gets every keypress
		// and normal navigation (tab switching, quit-on-q) is suspended.
		// Without this, typing a bucket name containing "q" while a
		// create dialog is open would quit the program instead of typing
		// a "q".
		if m.dialog != dialogNone {
			return m.handleDialogKey(msg)
		}

		if msg.String() != "ctrl+c" && m.activeTab == tabActivity {
			if act, handled := m.act.HandleKey(msg, m.activityTables()); handled {
				m.act = act
				return m, nil
			}
		}

		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit
		case "q", "esc":
			if msg.String() == "esc" && !m.embedded {
				return m, nil
			}
			return m.exitCmd()
		case "1", "2", "3", "4", "5":
			return m.switchTab(0, int(msg.String()[0]-'1'))
		case "tab", "right":
			return m.switchTab(1, -1)
		case "v":
			if m.monitorTab() {
				m.tileStyle = (m.tileStyle + 1) % 3
			}
			return m, nil
		case "w":
			if m.monitorTab() {
				m.window = nextWindow(m.window)
			}
			return m, nil
		case "+", "=":
			if m.monitorTab() && m.interval < maxInterval {
				m.interval += time.Second
			}
			return m, nil
		case "-", "_":
			if m.monitorTab() && m.interval > minInterval {
				m.interval -= time.Second
			}
			return m, nil
		case "shift+tab", "left":
			return m.switchTab(-1, -1)
		default:
			switch m.activeTab {
			case tabBuckets:
				return m.handleBucketsKey(msg)
			case tabKeys:
				return m.handleKeysKey(msg)
			}
		}
		return m, nil

	case snapshotMsg:
		snap := poller.Snapshot(msg)
		if m.hist != nil {
			screens.RecordTiles(m.hist, snap)
		}
		prev, first := m.snapshot, !m.hasSnapshot
		m.snapshot = mergeSnapshot(m.snapshot, snap)
		growing := m.hist != nil && screens.ResyncGrowing(m.hist, snap.FetchedAt)
		for _, e := range detectEvents(prev, m.snapshot, first, growing, m.resyncGrowing) {
			m.appendEvent(fmt.Sprintf("[%s] %s", snap.FetchedAt.Format("15:04:05"), e))
		}
		m.resyncGrowing = growing
		for id, info := range snap.BucketInfo {
			if m.bucketBase == nil {
				m.bucketBase = map[string]garage.BucketInfo{}
			}
			if _, ok := m.bucketBase[id]; !ok {
				m.bucketBase[id] = info
			}
		}
		if snap.StatusFetched {
			m.lastStatusAt = snap.FetchedAt
			if snap.ClusterErr == nil {
				m.lastGoodAt = snap.FetchedAt
			}
		}
		if snap.ListsFetched {
			m.lastListsAt = snap.FetchedAt
		}
		m.hasSnapshot = true
		// The bucket/key lists can shrink (a delete this session
		// performed, or one made elsewhere) — re-clamp so the selection
		// index never points past the end of the list screens.Buckets /
		// screens.Keys is about to render.
		m.selectedBucket = screens.ClampSelection(m.selectedBucket, len(m.snapshot.Buckets))
		m.selectedKey = screens.ClampSelection(m.selectedKey, len(m.snapshot.Keys))
		return m, m.tickCmd()

	case tickMsg:
		return m, m.pollCmd()

	case bucketMutationResultMsg:
		m.appendEvent(msg.summary())
		if msg.err == nil {
			// Refresh immediately rather than waiting up to `interval`
			// for the next scheduled poll, so the list the user is
			// looking at reflects what they just did.
			return m, m.fullPollCmd()
		}
		return m, nil

	case keyMutationResultMsg:
		m.appendEvent(msg.summary())
		if msg.err != nil {
			return m, nil
		}
		if msg.action == "create" && msg.created != nil {
			// The secret is shown exactly once, right here — never
			// logged (summary() below never includes it), never
			// persisted (docs/plans/PHASE_2_GARAGE_INSTALLER.md §3 point 4).
			m.openSecret(screens.SecretReveal{
				KeyName:         msg.created.Name,
				AccessKeyID:     msg.created.AccessKeyID,
				SecretAccessKey: msg.created.SecretAccessKey,
			})
		}
		return m, m.fullPollCmd()

	case guidedUserResultMsg:
		m.appendEvent(msg.summary())
		if msg.created != nil {
			// Show the secret even if the grant failed — a real key
			// with a real secret exists either way, and the event log
			// line above already says plainly whether it has bucket
			// access. Withholding the secret wouldn't undo the key.
			m.openSecret(screens.SecretReveal{
				KeyName:         msg.created.Name,
				AccessKeyID:     msg.created.AccessKeyID,
				SecretAccessKey: msg.created.SecretAccessKey,
			})
		}
		return m, m.fullPollCmd()

	case permissionResultMsg:
		m.appendEvent(msg.summary())
		return m, nil
	}

	return m, nil
}

// handleBucketsKey handles keys scoped to the BUCKETS tab when no dialog
// is open: list navigation, and opening the create/delete confirm
// dialogs. Actually performing the mutation happens later, in
// bucketMutationResultMsg's onConfirmed callback below — this function
// only ever opens a dialog, never calls garage.Client directly
// (docs/plans/PHASE_2_GARAGE_INSTALLER.md §3 point 5).
func (m Model) handleBucketsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "j", "down":
		m.selectedBucket = screens.ClampSelection(m.selectedBucket+1, len(m.snapshot.Buckets))
	case "k", "up":
		m.selectedBucket = screens.ClampSelection(m.selectedBucket-1, len(m.snapshot.Buckets))
	case "c":
		m.openConfirm(
			screens.NewCreateDialog("Create bucket", "Enter the bucket's alias:"),
			m.createBucketCmd,
		)
	case "d":
		if len(m.snapshot.Buckets) == 0 {
			return m, nil
		}
		bucket := m.snapshot.Buckets[m.selectedBucket]
		alias := bucket.DisplayName()
		id := bucket.ID
		m.openConfirm(
			screens.NewDeleteDialog("Delete bucket", fmt.Sprintf("Type %q to confirm deletion:", alias), alias),
			func(string) tea.Cmd { return m.deleteBucketCmd(id, alias) },
		)
	case "u":
		// Guided "create object-CRUD user for bucket" flow
		// (BUCKET_ADMIN.md's original spec, docs/plans/PHASE_2_GARAGE_INSTALLER.md
		// §1/§5 M5): create a new key, grant it read+write — never
		// owner — on the selected bucket, show the secret once.
		if len(m.snapshot.Buckets) == 0 {
			return m, nil
		}
		bucket := m.snapshot.Buckets[m.selectedBucket]
		alias := bucket.DisplayName()
		id := bucket.ID
		m.openConfirm(
			screens.NewCreateDialog("Create bucket user", fmt.Sprintf("Enter a name for the new key (read+write on %q):", alias)),
			func(keyName string) tea.Cmd { return m.createBucketUserCmd(id, alias, keyName) },
		)
	}
	return m, nil
}

// bucketMutationResultMsg carries the outcome of a CreateBucket or
// DeleteBucket call.
type bucketMutationResultMsg struct {
	action string // "create" or "delete", for the event-log line
	alias  string
	err    error
}

func (r bucketMutationResultMsg) summary() string {
	ts := time.Now().Format("15:04:05")
	if r.err != nil {
		// TruncateErr, not %v directly: mutation errors can be long,
		// multi-line Garage/Docker output (a real one found live: a 400
		// InvalidRequest with an embedded AWS-docs URL) — without this,
		// lipgloss word-wraps the whole thing across several lines and
		// blows out the compact event-log panel exactly like the
		// per-node SSH errors did before TruncateErr existed for those.
		return fmt.Sprintf("[%s] bucket %s %q failed: %s", ts, r.action, r.alias, screens.TruncateErr(r.err, eventLogErrMax))
	}
	return fmt.Sprintf("[%s] bucket %s %q ok", ts, r.action, r.alias)
}

// createBucketCmd is passed directly as an onConfirm callback (see
// handleBucketsKey's "c" case) — its signature (func(string) tea.Cmd) is
// exactly what openConfirm expects.
func (m Model) createBucketCmd(alias string) tea.Cmd {
	client, ok := m.adminClient()
	return func() tea.Msg {
		if !ok {
			return bucketMutationResultMsg{action: "create", alias: alias, err: fmt.Errorf("no reachable node to send this to")}
		}
		_, err := client.CreateBucket(context.Background(), alias)
		return bucketMutationResultMsg{action: "create", alias: alias, err: err}
	}
}

func (m Model) deleteBucketCmd(id, alias string) tea.Cmd {
	client, ok := m.adminClient()
	return func() tea.Msg {
		if !ok {
			return bucketMutationResultMsg{action: "delete", alias: alias, err: fmt.Errorf("no reachable node to send this to")}
		}
		err := client.DeleteBucket(context.Background(), id)
		return bucketMutationResultMsg{action: "delete", alias: alias, err: err}
	}
}

// guidedUserResultMsg carries the outcome of the guided
// create-bucket-user flow. It's two calls (CreateKey then
// AllowBucketKey), and they can fail independently — createErr means
// nothing happened; grantErr with created != nil means a real key now
// exists with NO bucket access, which the event log has to say plainly
// rather than implying success.
type guidedUserResultMsg struct {
	bucketAlias string
	keyName     string
	created     *garage.CreatedKey
	createErr   error
	grantErr    error
}

func (r guidedUserResultMsg) summary() string {
	ts := time.Now().Format("15:04:05")
	if r.createErr != nil {
		return fmt.Sprintf("[%s] create user %q for bucket %q failed at key creation: %s", ts, r.keyName, r.bucketAlias, screens.TruncateErr(r.createErr, eventLogErrMax))
	}
	if r.grantErr != nil {
		return fmt.Sprintf("[%s] created key %q but granting access to bucket %q failed: %s — key has NO bucket access", ts, r.keyName, r.bucketAlias, screens.TruncateErr(r.grantErr, eventLogErrMax))
	}
	return fmt.Sprintf("[%s] created key %q with read+write on bucket %q", ts, r.keyName, r.bucketAlias)
}

func (m Model) createBucketUserCmd(bucketID, bucketAlias, keyName string) tea.Cmd {
	client, ok := m.adminClient()
	return func() tea.Msg {
		if !ok {
			return guidedUserResultMsg{bucketAlias: bucketAlias, keyName: keyName, createErr: fmt.Errorf("no reachable node to send this to")}
		}
		created, err := client.CreateKey(context.Background(), keyName)
		if err != nil {
			return guidedUserResultMsg{bucketAlias: bucketAlias, keyName: keyName, createErr: err}
		}
		// Read+write, deliberately never owner — docs/plans/archive/BUCKET_ADMIN.md: "Do
		// NOT grant --owner" for this guided flow specifically.
		grantErr := client.AllowBucketKey(context.Background(), bucketID, created.AccessKeyID, garage.BucketKeyPermission{Read: true, Write: true})
		return guidedUserResultMsg{bucketAlias: bucketAlias, keyName: keyName, created: created, grantErr: grantErr}
	}
}

// handleKeysKey handles keys scoped to the KEYS tab when no dialog is
// open. Mirrors handleBucketsKey — see its doc comment for the "only
// opens a dialog, never calls garage.Client directly" rule.
func (m Model) handleKeysKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "j", "down":
		m.selectedKey = screens.ClampSelection(m.selectedKey+1, len(m.snapshot.Keys))
	case "k", "up":
		m.selectedKey = screens.ClampSelection(m.selectedKey-1, len(m.snapshot.Keys))
	case "c":
		m.openConfirm(
			screens.NewCreateDialog("Create key", "Enter the key's name:"),
			m.createKeyCmd,
		)
	case "d":
		if len(m.snapshot.Keys) == 0 {
			return m, nil
		}
		key := m.snapshot.Keys[m.selectedKey]
		name := key.Name
		id := key.ID
		m.openConfirm(
			screens.NewDeleteDialog("Delete key", fmt.Sprintf("Type %q to confirm deletion:", name), name),
			func(string) tea.Cmd { return m.deleteKeyCmd(id, name) },
		)
	case "g":
		// Grant read+write on a bucket named by alias. Doesn't need a
		// bucket-picker widget: the bucket is identified by typing its
		// alias, resolved against the current snapshot in
		// grantBucketAccessCmd (docs/plans/PHASE_2_GARAGE_INSTALLER.md §5 M5 —
		// deliberately narrower than a full picker UI for this
		// milestone).
		if len(m.snapshot.Keys) == 0 {
			return m, nil
		}
		key := m.snapshot.Keys[m.selectedKey]
		id, name := key.ID, key.Name
		m.openConfirm(
			screens.NewCreateDialog("Grant access", fmt.Sprintf("Enter the bucket alias to grant %q read+write access to:", name)),
			func(bucketAlias string) tea.Cmd { return m.grantBucketAccessCmd(id, name, bucketAlias) },
		)
	case "r":
		// Revoke ALL permissions (read+write+owner) on a named bucket —
		// a full, unambiguous revoke rather than needing a per-flag
		// picker UI. AllowBucketKey/DenyBucketKey's "true = act, false =
		// leave unchanged" semantics (see BucketKeyPermission's doc
		// comment) mean this can't accidentally grant anything.
		if len(m.snapshot.Keys) == 0 {
			return m, nil
		}
		key := m.snapshot.Keys[m.selectedKey]
		id, name := key.ID, key.Name
		m.openConfirm(
			screens.NewCreateDialog("Revoke access", fmt.Sprintf("Enter the bucket alias to revoke ALL of %q's access to:", name)),
			func(bucketAlias string) tea.Cmd { return m.revokeBucketAccessCmd(id, name, bucketAlias) },
		)
	}
	return m, nil
}

// permissionResultMsg carries the outcome of a grant or revoke.
type permissionResultMsg struct {
	action      string // "grant" or "revoke"
	keyName     string
	bucketAlias string
	err         error
}

func (r permissionResultMsg) summary() string {
	ts := time.Now().Format("15:04:05")
	if r.err != nil {
		return fmt.Sprintf("[%s] %s access for %q on bucket %q failed: %s", ts, r.action, r.keyName, r.bucketAlias, screens.TruncateErr(r.err, eventLogErrMax))
	}
	return fmt.Sprintf("[%s] %s access for %q on bucket %q ok", ts, r.action, r.keyName, r.bucketAlias)
}

func (m Model) grantBucketAccessCmd(keyID, keyName, bucketAlias string) tea.Cmd {
	bucket, found := m.findBucketByAlias(bucketAlias)
	if !found {
		return func() tea.Msg {
			return permissionResultMsg{action: "grant", keyName: keyName, bucketAlias: bucketAlias, err: fmt.Errorf("no bucket found with alias %q", bucketAlias)}
		}
	}
	client, ok := m.adminClient()
	return func() tea.Msg {
		if !ok {
			return permissionResultMsg{action: "grant", keyName: keyName, bucketAlias: bucketAlias, err: fmt.Errorf("no reachable node to send this to")}
		}
		err := client.AllowBucketKey(context.Background(), bucket.ID, keyID, garage.BucketKeyPermission{Read: true, Write: true})
		return permissionResultMsg{action: "grant", keyName: keyName, bucketAlias: bucketAlias, err: err}
	}
}

func (m Model) revokeBucketAccessCmd(keyID, keyName, bucketAlias string) tea.Cmd {
	bucket, found := m.findBucketByAlias(bucketAlias)
	if !found {
		return func() tea.Msg {
			return permissionResultMsg{action: "revoke", keyName: keyName, bucketAlias: bucketAlias, err: fmt.Errorf("no bucket found with alias %q", bucketAlias)}
		}
	}
	client, ok := m.adminClient()
	return func() tea.Msg {
		if !ok {
			return permissionResultMsg{action: "revoke", keyName: keyName, bucketAlias: bucketAlias, err: fmt.Errorf("no reachable node to send this to")}
		}
		err := client.DenyBucketKey(context.Background(), bucket.ID, keyID, garage.BucketKeyPermission{Read: true, Write: true, Owner: true})
		return permissionResultMsg{action: "revoke", keyName: keyName, bucketAlias: bucketAlias, err: err}
	}
}

// keyMutationResultMsg carries the outcome of a CreateKey or DeleteKey
// call. created is only set for a successful create — Update uses it to
// open the one-shot secret-reveal dialog; summary() never includes the
// secret, so it can never end up in the event log even by accident.
type keyMutationResultMsg struct {
	action  string // "create" or "delete"
	name    string
	err     error
	created *garage.CreatedKey
}

func (r keyMutationResultMsg) summary() string {
	ts := time.Now().Format("15:04:05")
	if r.err != nil {
		return fmt.Sprintf("[%s] key %s %q failed: %s", ts, r.action, r.name, screens.TruncateErr(r.err, eventLogErrMax))
	}
	return fmt.Sprintf("[%s] key %s %q ok", ts, r.action, r.name)
}

func (m Model) createKeyCmd(name string) tea.Cmd {
	client, ok := m.adminClient()
	return func() tea.Msg {
		if !ok {
			return keyMutationResultMsg{action: "create", name: name, err: fmt.Errorf("no reachable node to send this to")}
		}
		created, err := client.CreateKey(context.Background(), name)
		return keyMutationResultMsg{action: "create", name: name, err: err, created: created}
	}
}

func (m Model) deleteKeyCmd(id, name string) tea.Cmd {
	client, ok := m.adminClient()
	return func() tea.Msg {
		if !ok {
			return keyMutationResultMsg{action: "delete", name: name, err: fmt.Errorf("no reachable node to send this to")}
		}
		err := client.DeleteKey(context.Background(), id)
		return keyMutationResultMsg{action: "delete", name: name, err: err}
	}
}

// handleDialogKey processes one keypress while a modal dialog is open.
// Called only when m.dialog != dialogNone (see the KeyPressMsg case
// above).
func (m Model) handleDialogKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch m.dialog {
	case dialogSecret:
		// Any key dismisses the secret-reveal screen — there's nothing
		// to validate, just an acknowledgment that the user has seen it.
		m.closeDialog()
		return m, nil

	case dialogConfirm:
		isEnter := msg.Code == tea.KeyEnter || msg.Code == tea.KeyReturn
		isEscape := msg.Code == tea.KeyEscape || msg.Code == tea.KeyEsc
		isBackspace := msg.Code == tea.KeyBackspace

		switch m.confirm.HandleKey(msg.Text, isEnter, isEscape, isBackspace) {
		case screens.KeyResultCancelled:
			m.closeDialog()
		case screens.KeyResultSubmitted:
			value := m.confirm.Value()
			onConfirmed := m.onConfirmed
			m.closeDialog()
			if onConfirmed != nil {
				return m, onConfirmed(value)
			}
		}
		return m, nil
	}

	return m, nil
}

// mergeSnapshot folds a newly-completed poll into the previous one:
// per-node reachability and the poll timestamp are always current, but
// cluster-wide fields (Status/Health/Buckets/Keys) only get replaced when
// the new poll actually succeeded — a total-failure poll keeps whatever
// cluster-wide data was last known good instead of wiping it to nil. This
// is the concrete mechanism behind docs/plans/PHASE_1_GARAGE_INSTALLER.md §4's "never
// blank the screen" rule.
//
// Since Phase 4 a poll may also skip the admin API or the lists
// (poller.Options): whatever it didn't fetch carries over unchanged,
// including each node's admin-API reachability (Err).
func mergeSnapshot(old, next poller.Snapshot) poller.Snapshot {
	merged := next // metrics, host stats and FetchedAt always come from the latest poll
	if !next.StatusFetched {
		merged.Status, merged.Health, merged.ClusterErr = old.Status, old.Health, old.ClusterErr
		prevErr := map[string]error{}
		for _, r := range old.NodeResults {
			prevErr[r.Alias] = r.Err
		}
		merged.NodeResults = append([]poller.NodeResult(nil), next.NodeResults...)
		for i := range merged.NodeResults {
			merged.NodeResults[i].Err = prevErr[merged.NodeResults[i].Alias]
		}
	}
	if !next.ListsFetched {
		merged.Buckets, merged.Keys, merged.BucketInfo = old.Buckets, old.Keys, old.BucketInfo
	}
	if next.ClusterErr != nil {
		merged.Status = old.Status
		merged.Health = old.Health
		merged.Buckets = old.Buckets
		merged.Keys = old.Keys
		merged.BucketInfo = old.BucketInfo
	}
	return merged
}

// Poll interval bounds for +/- (PHASE_4 §3.3).
const (
	minInterval = time.Second
	maxInterval = 10 * time.Second
)

// windows are what `w` cycles through.
var windows = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

func nextWindow(d time.Duration) time.Duration {
	for i, w := range windows {
		if w == d {
			return windows[(i+1)%len(windows)]
		}
	}
	return windows[0]
}

func (m Model) monitorTab() bool {
	return m.activeTab == tabOverview || m.activeTab == tabNodes || m.activeTab == tabActivity
}

func (m Model) activityTables() [screens.NumTables]screens.Table {
	return screens.BuildTables(m.snapshot, m.bucketBase)
}
