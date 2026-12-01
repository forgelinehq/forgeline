// Package update finds, downloads, checks and swaps in a newer Forgeline binary (design note 058). It talks only to the
// GitHub Releases of one repository, checks the download against the release's SHA256SUMS, and keeps the old binary so a
// bad update can be undone. It never decides when to update: the server and the command line do.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultRepo is where releases come from.
const DefaultRepo = "forgelinehq/forgeline"

// Channels. Off is the setting that does nothing.
const (
	Off    = "off"
	Stable = "stable" // tagged releases
	Edge   = "edge"   // a rolling pre-release rebuilt for every green commit of main
)

const (
	maxBinary = 300 << 20
	maxText   = 1 << 20
)

// Release is what a channel currently offers.
type Release struct {
	Tag     string            // the release tag: v0.2.0, or edge
	Version string            // what it will report: v0.2.0, or v0.1.0-253-g7bf5c15
	Assets  map[string]string // asset name to download address
	Notes   string
}

// Client reaches GitHub. The zero value is not usable: use NewClient.
type Client struct {
	HTTP *http.Client
	API  string // https://api.github.com
	Repo string
	// AllowHost says which hosts a download may be fetched from. GitHub serves release files from its own hosts, after a
	// redirect; nothing else is followed.
	AllowHost func(host string) bool
}

// NewClient is a client for this project's releases.
func NewClient() *Client {
	c := &Client{API: "https://api.github.com", Repo: DefaultRepo, AllowHost: githubHost}
	c.HTTP = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: c.checkRedirect}
	return c
}

func githubHost(h string) bool {
	return h == "github.com" || h == "api.github.com" || strings.HasSuffix(h, ".githubusercontent.com")
}

func (c *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" && !c.loopback(req.URL) || !c.AllowHost(req.URL.Hostname()) {
		return fmt.Errorf("refused a redirect to %s", req.URL.Host)
	}
	return nil
}

// loopback is true only for the test servers of this package's own tests.
func (c *Client) loopback(u *url.URL) bool {
	return u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost") && strings.HasPrefix(c.API, "http://")
}

func (c *Client) get(ctx context.Context, address string, limit int64) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "https" && !c.loopback(u)) || !c.AllowHost(u.Hostname()) {
		return nil, fmt.Errorf("refused to fetch %q: only GitHub's release files are fetched, over https", address)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "forgeline-updater")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %d for %s", resp.StatusCode, u.Path)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", u.Path, limit)
	}
	return b, nil
}

type ghRelease struct {
	TagName    string `json:"tag_name"`
	Prerelease bool   `json:"prerelease"`
	Draft      bool   `json:"draft"`
	Body       string `json:"body"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// Latest is the newest release of a channel.
func (c *Client) Latest(ctx context.Context, channel string) (Release, error) {
	var path string
	switch channel {
	case Stable:
		path = "/repos/" + c.Repo + "/releases/latest"
	case Edge:
		path = "/repos/" + c.Repo + "/releases/tags/edge"
	default:
		return Release{}, fmt.Errorf("channel: %q, want stable or edge", channel)
	}
	b, err := c.get(ctx, c.API+path, maxText)
	if err != nil {
		return Release{}, err
	}
	var g ghRelease
	if err := json.Unmarshal(b, &g); err != nil || g.TagName == "" || g.Draft {
		return Release{}, errors.New("GitHub's answer about the release could not be read")
	}
	if channel == Stable && g.Prerelease {
		return Release{}, errors.New("the latest release is a pre-release, which the stable channel does not take")
	}
	r := Release{Tag: g.TagName, Version: g.TagName, Assets: map[string]string{}, Notes: g.Body}
	for _, a := range g.Assets {
		r.Assets[a.Name] = a.URL
	}
	if channel == Edge {
		u, ok := r.Assets["VERSION"]
		if !ok {
			return Release{}, errors.New("the edge release has no VERSION file")
		}
		v, err := c.get(ctx, u, 256)
		if err != nil {
			return Release{}, err
		}
		r.Version = strings.TrimSpace(string(v))
		if !versionRE.MatchString(r.Version) {
			return Release{}, fmt.Errorf("the edge release's version %q is not one", r.Version)
		}
	}
	return r, nil
}

// AssetName is the file for an operating system and architecture.
func (r Release) AssetName(goos, goarch string) string {
	name := "forgeline_" + r.Tag + "_" + goos + "_" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

var versionRE = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-(\d+)-g([0-9a-f]{4,40}))?$`)

type parsed struct{ major, minor, patch, ahead int }

func parseVersion(v string) (parsed, bool) {
	m := versionRE.FindStringSubmatch(v)
	if m == nil {
		return parsed{}, false
	}
	n := func(s string) int { i, _ := strconv.Atoi(s); return i }
	return parsed{n(m[1]), n(m[2]), n(m[3]), n(m[4])}, true
}

// Newer says whether candidate is newer than current. A development build, or one with local changes, never updates:
// nothing says which release it is.
func Newer(current, candidate string) (bool, error) {
	cur, ok := parseVersion(strings.TrimSuffix(current, "-dirty"))
	if !ok || strings.HasSuffix(current, "-dirty") || current == "0.0.0-dev" {
		return false, fmt.Errorf("this is a development build (%s), which does not update itself", current)
	}
	cand, ok := parseVersion(candidate)
	if !ok {
		return false, fmt.Errorf("the offered version %q is not one", candidate)
	}
	a := [4]int{cur.major, cur.minor, cur.patch, cur.ahead}
	b := [4]int{cand.major, cand.minor, cand.patch, cand.ahead}
	for i := range a {
		if a[i] != b[i] {
			return b[i] > a[i], nil
		}
	}
	return false, nil
}

// Fetch downloads the file for this system into dir, checks it against the release's SHA256SUMS and returns its path.
// Nothing that fails the check is left behind.
func (c *Client) Fetch(ctx context.Context, r Release, goos, goarch, dir string) (string, error) {
	name := r.AssetName(goos, goarch)
	file, ok := r.Assets[name]
	if !ok {
		return "", fmt.Errorf("the release has no file for %s/%s (%s)", goos, goarch, name)
	}
	sums, ok := r.Assets["SHA256SUMS"]
	if !ok {
		return "", errors.New("the release has no SHA256SUMS, so the download cannot be checked")
	}
	list, err := c.get(ctx, sums, maxText)
	if err != nil {
		return "", err
	}
	want := ""
	for _, line := range strings.Split(string(list), "\n") {
		if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			want = strings.ToLower(f[0])
		}
	}
	if len(want) != 64 {
		return "", fmt.Errorf("SHA256SUMS does not list %s", name)
	}
	body, err := c.get(ctx, file, maxBinary)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != want {
		return "", fmt.Errorf("the download of %s does not match its checksum, so it was not used", name)
	}
	f, err := os.CreateTemp(dir, ".forgeline-update-*")
	if err != nil {
		return "", fmt.Errorf("cannot write beside the running program: %w", err)
	}
	defer func() {
		if err != nil {
			os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(body); err != nil {
		f.Close()
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	if err = os.Chmod(f.Name(), 0o755); err != nil {
		return "", err
	}
	return f.Name(), nil
}

// Swap puts newFile in place of the program at exe and keeps the old one next to it as exe+".previous". The rename is
// atomic, so there is no moment with no program there.
func Swap(exe, newFile string) (previous string, err error) {
	previous = exe + ".previous"
	if err := copyFile(exe, previous); err != nil {
		return "", fmt.Errorf("keeping the old program: %w", err)
	}
	if err := os.Rename(newFile, exe); err != nil {
		return "", fmt.Errorf("putting the new program in place: %w", err)
	}
	return previous, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(to), ".forgeline-previous-*")
	if err != nil {
		return err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), to)
}

// Writable says whether a new program can be put beside exe.
func Writable(exe string) error {
	f, err := os.CreateTemp(filepath.Dir(exe), ".forgeline-probe-*")
	if err != nil {
		return fmt.Errorf("the directory of the program (%s) is not writable by the server's user", filepath.Dir(exe))
	}
	f.Close()
	return os.Remove(f.Name())
}

// InContainer says whether this process runs in a container, where the way to update is a new image.
func InContainer() bool {
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return os.Getenv("KUBERNETES_SERVICE_HOST") != ""
}
