package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/sshexec"
)

// Conn is a node connection the engine can run commands on and tunnel
// TCP through. *sshexec.Client implements it.
type Conn interface {
	Runner
	Dial(network, addr string) (net.Conn, error)
}

// Step is one resumable install step (§7 steps 5-10).
type Step struct {
	Name  string // key in State.Done
	Title string
	run   func(ctx context.Context) error
}

// Run executes the step and records it as done in the state file.
func (st Step) Run(ctx context.Context, e *Engine) error {
	if e.State.Done[st.Name] {
		e.logf("%s: already done in an earlier run, skipping", st.Title)
		return nil
	}
	if err := st.run(ctx); err != nil {
		return err
	}
	e.State.Done[st.Name] = true
	return e.State.Save()
}

// Engine runs an install against one node, or two.
type Engine struct {
	// Conn and Garage reach the first node.
	Conn   Conn
	Garage *garage.Client
	// Peers reach the nodes of State.Peers, in the same order.
	Peers []Peer
	State *State
	// Log receives progress lines. It must not be given secrets, and the
	// engine never passes it any.
	Log func(string)
}

// Peer is the connection to one further node.
type Peer struct {
	Conn   Conn
	Garage *garage.Client
}

// members pairs every node of the install with its connection.
func (e *Engine) members() ([]*Member, error) {
	s := e.State
	if len(e.Peers) != len(s.Peers) {
		return nil, fmt.Errorf("install has %d further nodes but %d connections", len(s.Peers), len(e.Peers))
	}
	out := []*Member{{Node: config.Node{Host: s.Settings.Host}, Conn: e.Conn, Garage: e.Garage, Facts: &s.Facts}}
	for i := range s.Peers {
		out = append(out, &Member{Node: config.Node{Host: s.Peers[i].Host}, Conn: e.Peers[i].Conn, Garage: e.Peers[i].Garage, Facts: &s.Peers[i].Facts})
	}
	return out, nil
}

// each runs f on every node in turn, stopping at the first failure.
func (e *Engine) each(f func(i int, m *Member) error) error {
	ms, err := e.members()
	if err != nil {
		return err
	}
	for i, m := range ms {
		if err := f(i, m); err != nil {
			return err
		}
	}
	return nil
}

// nodeAddr and nodeID are node i's RPC address and ID.
func (s *State) nodeAddr(i int) string {
	if i == 0 {
		return s.RPCPublicAddr
	}
	return s.Peers[i-1].RPCPublicAddr
}

func (s *State) nodeID(i int) *string {
	if i == 0 {
		return &s.NodeID
	}
	return &s.Peers[i-1].NodeID
}

// NewState starts a fresh install: secrets are generated here, once.
func NewState(s Settings, f *Facts, rpcPublicIP string) (*State, error) {
	sec, err := NewSecrets()
	if err != nil {
		return nil, err
	}
	return &State{
		Settings:      s,
		Facts:         *f,
		Secrets:       sec,
		RPCPublicAddr: net.JoinHostPort(rpcPublicIP, fmt.Sprint(Ports.RPC)),
		Done:          map[string]bool{},
		StartedAt:     time.Now().UTC(),
	}, nil
}

func (e *Engine) logf(format string, args ...any) {
	if e.Log != nil {
		e.Log(fmt.Sprintf(format, args...))
	}
}

// Steps returns the install steps in order.
func (e *Engine) Steps() []Step {
	steps := []Step{
		{"files", "Write garage.toml and docker-compose.yml", e.writeFiles},
		{"pull", "Pull the Garage image", e.pull},
		{"up", "Start the container", e.up},
		{"wait", "Wait for Garage to start", e.waitUp},
		{"layout", "Assign the storage layout", e.layout},
		{"health", "Wait for the cluster to be healthy", e.health},
		{"smoke", "Smoke test: bucket, key, S3 put/get/delete", e.smoke},
		{"save", "Save the cluster config file", e.save},
	}
	if len(e.State.Peers) > 0 {
		steps = slices.Insert(steps, 4, Step{"connect", "Connect the nodes", e.connect})
	}
	return steps
}

func (e *Engine) exec(ctx context.Context, timeout time.Duration, cmd string) (string, error) {
	out, err := run(ctx, e.Conn, timeout, cmd)
	if err != nil {
		return out, errors.New(TruncateOneLine(remoteErr(err), 300))
	}
	return out, nil
}

// writeFile writes content to p on the node via stdin (never argv: the
// content may be secret), mode 0600, atomically.
func (e *Engine) writeFile(ctx context.Context, p, content string) error {
	q := sshexec.ShellQuote(p)
	tmp := sshexec.ShellQuote(p + ".tmp")
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	if _, err := e.Conn.RunInput(cctx, "umask 077 && cat > "+tmp+" && mv -f "+tmp+" "+q, []byte(content)); err != nil {
		return fmt.Errorf("writing %s: %s", p, remoteErr(err))
	}
	return nil
}

func (e *Engine) writeFiles(ctx context.Context) error {
	st := e.State
	return e.each(func(i int, m *Member) error {
		f, w, q := m.Facts, m.Facts.Workdir, sshexec.ShellQuote
		if _, err := m.exec(ctx, checkTimeout, fmt.Sprintf("mkdir -p %s %s && chmod 700 %s %s %s",
			q(m.file("data")), q(m.file("meta")), q(w), q(m.file("data")), q(m.file("meta")))); err != nil {
			return err
		}
		node := &Engine{Conn: m.Conn}
		toml := GarageToml(TomlInput{ReplicationFactor: 1 + len(st.Peers), RPCPublicAddr: st.nodeAddr(i), Secrets: st.Secrets, Region: st.Settings.S3Region()})
		if err := node.writeFile(ctx, m.file("garage.toml"), toml); err != nil {
			return err
		}
		compose := Compose(ComposeInput{GarageVersion: st.Settings.GarageVersion, DockerKind: f.DockerKind, UID: f.Identity.UID, GID: f.Identity.GID, Hostname: m.Node.Host})
		if err := node.writeFile(ctx, m.file("docker-compose.yml"), compose); err != nil {
			return err
		}
		e.logf("%s: wrote %s/garage.toml (0600) and docker-compose.yml", m.Node.Host, w)
		return nil
	})
}

func (e *Engine) pull(ctx context.Context) error {
	return e.each(func(_ int, m *Member) error {
		e.logf("%s: pulling %s:%s (can take a few minutes)", m.Node.Host, Image, e.State.Settings.GarageVersion)
		_, err := m.exec(ctx, 15*time.Minute, m.Facts.composeCmd("pull --quiet"))
		return err
	})
}

func (e *Engine) up(ctx context.Context) error {
	return e.each(func(_ int, m *Member) error {
		if _, err := m.exec(ctx, 2*time.Minute, m.Facts.composeCmd("up -d")); err != nil {
			return err
		}
		e.logf("%s: container started", m.Node.Host)
		return nil
	})
}

func (e *Engine) waitUp(ctx context.Context) error {
	seen := map[string]string{}
	return e.each(func(i int, m *Member) error {
		id, err := m.waitSelf(ctx)
		if err != nil {
			return err
		}
		if other, dup := seen[id]; dup {
			return fmt.Errorf("%s and %s report the same node ID: they must not share metadata", other, m.Node.Host)
		}
		seen[id] = m.Node.Host
		*e.State.nodeID(i) = id
		e.logf("%s: Garage is up, node %s…", m.Node.Host, short(id))
		return nil
	})
}

// connect introduces the other nodes to the first one, and waits until it
// sees them all. Garage remembers its peers across restarts.
func (e *Engine) connect(ctx context.Context) error {
	ms, err := e.members()
	if err != nil {
		return err
	}
	for i := 1; i < len(ms); i++ {
		peer := *e.State.nodeID(i) + "@" + e.State.nodeAddr(i)
		if _, err := ms[0].garageCLI(ctx, time.Minute, "node connect "+sshexec.ShellQuote(peer)); err != nil {
			return fmt.Errorf("%w (is port %d open between the nodes?)", err, Ports.RPC)
		}
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		st, err := e.Garage.GetClusterStatus(ctx)
		if err == nil {
			up := map[string]bool{}
			for _, n := range st.Nodes {
				up[n.ID] = n.IsUp
			}
			all := true
			for i := range ms {
				all = all && up[*e.State.nodeID(i)]
			}
			if all {
				e.logf("all %d nodes see each other", len(ms))
				return nil
			}
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("the nodes didn't see each other within 60s: check port %d between them", Ports.RPC)
}

// layout gives every node its own zone, so each object has a copy on each.
func (e *Engine) layout(ctx context.Context) error {
	ms, err := e.members()
	if err != nil {
		return err
	}
	l, err := e.Garage.GetClusterLayout(ctx)
	if err != nil {
		return err
	}
	missing := 0
	for i := range ms {
		if *e.State.nodeID(i) == "" {
			return errors.New("node ID unknown: the wait step didn't record it")
		}
		if l.RoleFor(*e.State.nodeID(i)) == nil {
			missing++
		}
	}
	if missing == 0 {
		e.logf("every node already has a role, layout version %d", l.Version)
		return nil
	}
	capacity := int64(e.State.Settings.CapacityGB) << 30
	var version int64
	for i := range ms {
		staged, err := e.Garage.AssignRole(ctx, *e.State.nodeID(i), fmt.Sprintf("dc%d", i+1), capacity)
		if err != nil {
			return err
		}
		version = staged.Version + 1
	}
	if err := e.Garage.ApplyClusterLayout(ctx, version); err != nil {
		return err
	}
	e.logf("layout version %d applied: %d zone(s), %d GiB each", version, len(ms), e.State.Settings.CapacityGB)
	return nil
}

func (e *Engine) health(ctx context.Context) error {
	want := 1 + len(e.State.Peers)
	deadline := time.Now().Add(60 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		h, err := e.Garage.GetClusterHealth(ctx)
		if err == nil && h.Status == "healthy" && h.StorageNodesUp == want {
			e.logf("cluster healthy: %d/%d nodes, %d/%d partitions with quorum", h.StorageNodesUp, want, h.PartitionsQuorum, h.Partitions)
			return nil
		}
		if err != nil {
			last = remoteErr(err)
		} else {
			last = fmt.Sprintf("status %s, %d of %d nodes up", h.Status, h.StorageNodesUp, want)
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("cluster not healthy after 60s: %s", TruncateOneLine(last, 200))
}

// WithScratchBucket creates a throwaway bucket and a read/write key
// through the guarded Phase 2 client, hands fn an S3 client tunnelled
// through SSH to the node's 127.0.0.1:3900, and always deletes the key
// and bucket afterwards. fn must delete the objects it writes (a bucket
// with objects in it can't be deleted); cleanup reports anything left.
func WithScratchBucket(ctx context.Context, conn Conn, g *garage.Client, region string, logf func(string, ...any), fn func(s3 *minio.Client, bucket string) error) (err error) {
	name := fmt.Sprintf("garage-tui-selftest-%d", time.Now().Unix())
	bucket, err := g.CreateBucket(ctx, name)
	if err != nil {
		return fmt.Errorf("create bucket: %w", err)
	}
	logf("created bucket %s", name)
	var key *garage.CreatedKey
	defer func() {
		var leftovers []string
		if key != nil {
			if derr := g.DeleteKey(context.Background(), key.AccessKeyID); derr != nil {
				leftovers = append(leftovers, "key "+key.AccessKeyID)
			}
		}
		if derr := g.DeleteBucket(context.Background(), bucket.ID); derr != nil {
			leftovers = append(leftovers, "bucket "+name)
		}
		if len(leftovers) > 0 {
			msg := "cleanup left behind: " + strings.Join(leftovers, ", ")
			logf("%s", msg)
			if err == nil {
				err = errors.New(msg)
			}
		} else {
			logf("deleted the self-test key and bucket")
		}
	}()

	key, err = g.CreateKey(ctx, name)
	if err != nil {
		return fmt.Errorf("create key: %w", err)
	}
	if err = g.AllowBucketKey(ctx, bucket.ID, key.AccessKeyID, garage.BucketKeyPermission{Read: true, Write: true}); err != nil {
		return fmt.Errorf("grant read/write: %w", err)
	}
	logf("created key and granted read/write")

	tr := &http.Transport{
		DialContext: func(_ context.Context, network, _ string) (net.Conn, error) {
			return conn.Dial(network, fmt.Sprintf("127.0.0.1:%d", Ports.S3))
		},
	}
	s3, err := minio.New(fmt.Sprintf("127.0.0.1:%d", Ports.S3), &minio.Options{
		Creds:        credentials.NewStaticV4(key.AccessKeyID, key.SecretAccessKey, ""),
		Region:       region,
		BucketLookup: minio.BucketLookupPath,
		Transport:    tr,
	})
	if err != nil {
		return fmt.Errorf("S3 client: %w", err)
	}
	return fn(s3, name)
}

// smoke round-trips one object through each node's S3 port, so a node that
// is up but not serving S3 is caught.
func (e *Engine) smoke(ctx context.Context) error {
	return e.each(func(_ int, m *Member) error { return e.roundTrip(ctx, m) })
}

func (e *Engine) roundTrip(ctx context.Context, m *Member) error {
	return WithScratchBucket(ctx, m.Conn, e.Garage, e.State.Settings.S3Region(), e.logf, func(s3 *minio.Client, name string) (err error) {
		putDone := false
		defer func() {
			if putDone {
				_ = s3.RemoveObject(context.Background(), name, "selftest.txt", minio.RemoveObjectOptions{})
			}
		}()
		body := []byte("garage-tui self-test " + name + "\n")
		// Garage can take a moment to see a freshly granted permission.
		for attempt := 0; ; attempt++ {
			_, err = s3.PutObject(ctx, name, "selftest.txt", bytes.NewReader(body), int64(len(body)), minio.PutObjectOptions{ContentType: "text/plain"})
			if err == nil || attempt >= 4 {
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil {
			return fmt.Errorf("S3 put: %w", err)
		}
		putDone = true
		obj, err := s3.GetObject(ctx, name, "selftest.txt", minio.GetObjectOptions{})
		if err != nil {
			return fmt.Errorf("S3 get: %w", err)
		}
		got, err := io.ReadAll(obj)
		obj.Close()
		if err != nil {
			return fmt.Errorf("S3 get: %w", err)
		}
		if !bytes.Equal(got, body) {
			return fmt.Errorf("S3 get returned %d bytes that don't match what was written", len(got))
		}
		if err = s3.RemoveObject(ctx, name, "selftest.txt", minio.RemoveObjectOptions{}); err != nil {
			return fmt.Errorf("S3 delete: %w", err)
		}
		putDone = false
		e.logf("%s: S3 put, get and delete of one object succeeded", m.Node.Host)
		return nil
	})
}

// ClusterFile builds the per-cluster config file for this install.
func (e *Engine) ClusterFile() *config.GarageClusterFile {
	s, f := e.State.Settings, e.State.Facts
	node := func(name, host, user string, f Facts) config.Node {
		return config.Node{Name: name, Host: host, SSHUser: user,
			Platform: f.Platform.OS, Arch: f.Platform.Arch, DockerKind: f.DockerKind,
			DockerBin: f.DockerBin, DockerHost: f.DockerHost, Workdir: f.Workdir}
	}
	kind, nodes := "single", []config.Node{node(s.ClusterName, s.Host, s.SSHUser, f)}
	if len(e.State.Peers) > 0 {
		// Monitoring pairs Garage's hostnames with node names.
		kind, nodes = "dual", []config.Node{node(s.Host, s.Host, s.SSHUser, f)}
		for _, p := range e.State.Peers {
			nodes = append(nodes, node(p.Host, p.Host, p.SSHUser, p.Facts))
		}
	}
	return &config.GarageClusterFile{
		ClusterName:    s.ClusterName,
		DeploymentType: kind,
		Nodes:          nodes,
		Cluster: config.Cluster{
			RPCSecret: e.State.Secrets.RPCSecret, AdminToken: e.State.Secrets.AdminToken, MetricsToken: e.State.Secrets.MetricsToken,
			CapacityPerNode: fmt.Sprintf("%dG", s.CapacityGB), DataDir: path.Join(f.Workdir, "data"), MetaDir: path.Join(f.Workdir, "meta"),
			Workdir: f.Workdir, GarageVersion: s.GarageVersion, Region: s.S3Region(), ReplicationFactor: len(nodes),
			Ports: config.Ports{S3API: Ports.S3, RPC: Ports.RPC, S3Web: Ports.Web, Admin: Ports.Admin},
		},
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
	}
}

func (e *Engine) save(ctx context.Context) error {
	p, err := config.SaveNew(e.ClusterFile())
	if err != nil {
		return err
	}
	e.State.ClusterFile = p
	e.logf("saved %s (0600)", p)
	return nil
}

func short(id string) string {
	if len(id) > 16 {
		return id[:16]
	}
	return id
}
