package install

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

// FallbackGarageVersion is used only when Docker Hub can't be reached.
// The installer otherwise always defaults to the latest release.
const FallbackGarageVersion = "v2.6.0"

const hubTagsURL = "https://hub.docker.com/v2/repositories/dxflrs/garage/tags?page_size=100&ordering=last_updated"

var releaseTagRE = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// LatestGarageVersion asks Docker Hub for dxflrs/garage's tags and
// returns the highest vX.Y.Z release tag (commit-hash and pre-release
// tags are ignored). It sends no information about the user or the
// cluster: it's the public tag list.
func LatestGarageVersion(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hubTagsURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Docker Hub returned %s", resp.Status)
	}
	var body struct {
		Results []struct {
			Name string `json:"name"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("parsing Docker Hub tags: %w", err)
	}
	var names []string
	for _, r := range body.Results {
		names = append(names, r.Name)
	}
	v := highestRelease(names)
	if v == "" {
		return "", fmt.Errorf("no vX.Y.Z release tags found")
	}
	return v, nil
}

// highestRelease returns the highest vX.Y.Z tag in names, or "".
func highestRelease(names []string) string {
	best, bestKey := "", [3]int{-1, -1, -1}
	for _, n := range names {
		m := releaseTagRE.FindStringSubmatch(n)
		if m == nil {
			continue
		}
		var k [3]int
		for i := 0; i < 3; i++ {
			k[i], _ = strconv.Atoi(m[i+1])
		}
		if k[0] > bestKey[0] || (k[0] == bestKey[0] && (k[1] > bestKey[1] || (k[1] == bestKey[1] && k[2] > bestKey[2]))) {
			best, bestKey = n, k
		}
	}
	return best
}
