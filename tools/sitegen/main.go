// Command sitegen builds the static MNS lookup site from a running indexer.
//
// It reads every name from the indexer, compares the registry with any peer
// indexers, and writes:
//
//	registry.json        the whole registry; the site's only data source
//	index.html, app.js   the search page, which reads registry.json
//	n/NAME/index.html    one page per name, with link-preview metadata
//	404.html             sends n/NAME/ links without a page to the search page
//
// The output needs no server: GitHub Pages or any static host can serve it.
//
// Usage: go run ./tools/sitegen --indexer http://127.0.0.1:8080 --out site \
//
//	--site-url https://example.github.io/xns [--peer URL ...]
package main

import (
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/exilens/xns/pkg/xns"
)

//go:embed static
var staticFiles embed.FS

//go:embed name.html
var nameTemplate string

//go:embed notfound.html
var notFoundTemplate string

type peerFlags []string

func (p *peerFlags) String() string     { return strings.Join(*p, ",") }
func (p *peerFlags) Set(v string) error { *p = append(*p, v); return nil }

// Registry is the content of registry.json.
type Registry struct {
	Network       string    `json:"network"`
	Height        uint64    `json:"height"`
	DurableHeight uint64    `json:"durable_height"`
	GeneratedAt   time.Time `json:"generated_at"`
	Names         []Name    `json:"names"`
	Peers         []Peer    `json:"peers"`
}

type Name struct {
	Name             string   `json:"name"`
	OwnerKey         string   `json:"owner_key"`
	OnionAddress     string   `json:"onion_address"`
	FirstClaimHeight uint64   `json:"first_claim_height"`
	Finalized        bool     `json:"finalized"`
	SourceTxIDs      []string `json:"source_txids"`
}

// Peer is the result of comparing the registry with another indexer.
type Peer struct {
	Indexer    string   `json:"indexer"`
	OK         bool     `json:"ok"`
	Error      string   `json:"error,omitempty"`
	Height     uint64   `json:"height,omitempty"`
	Compared   int      `json:"compared,omitempty"`
	Mismatches []string `json:"mismatches,omitempty"`
}

func main() {
	indexer := flag.String("indexer", "", "URL of the running MNS indexer to read")
	out := flag.String("out", "site", "output directory")
	siteURL := flag.String("site-url", "", "public URL of the site, for link previews")
	var peers peerFlags
	flag.Var(&peers, "peer", "other MNS indexer URL to compare with (repeatable)")
	flag.Parse()
	if *indexer == "" {
		log.Fatal("--indexer is required")
	}

	reg, err := readRegistry(*indexer)
	if err != nil {
		log.Fatal(err)
	}
	for _, p := range peers {
		reg.Peers = append(reg.Peers, comparePeer(p, reg))
	}
	if err := writeSite(*out, strings.TrimRight(*siteURL, "/"), reg); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s: %d names at %s height %d, %d peers", *out, len(reg.Names), reg.Network, reg.Height, len(reg.Peers))
}

var client = &http.Client{Timeout: 30 * time.Second}

func getJSON(u string, v any) error {
	resp, err := client.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d: %s", u, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.Unmarshal(body, v)
}

type status struct {
	Network       string `json:"network"`
	Ready         bool   `json:"ready"`
	Height        uint64 `json:"height"`
	DurableHeight uint64 `json:"durable_height"`
}

type apiName struct {
	Name             string   `json:"name"`
	OwnerKey         string   `json:"owner_key"`
	FirstClaimHeight uint64   `json:"first_claim_height"`
	Active           bool     `json:"active"`
	Finalized        bool     `json:"finalized"`
	SourceTxIDs      []string `json:"source_txids"`
}

func listNames(base string) ([]apiName, error) {
	var all []apiName
	const limit = 500
	for offset := 0; ; offset += limit {
		var page struct {
			Count int       `json:"count"`
			Items []apiName `json:"items"`
		}
		u := fmt.Sprintf("%s/names?limit=%d&offset=%d", base, limit, offset)
		if err := getJSON(u, &page); err != nil {
			return nil, err
		}
		for _, n := range page.Items {
			if n.Active {
				all = append(all, n)
			}
		}
		if page.Count < limit {
			return all, nil
		}
	}
}

func readRegistry(indexer string) (Registry, error) {
	base := strings.TrimRight(indexer, "/")
	var st status
	if err := getJSON(base+"/status", &st); err != nil {
		return Registry{}, err
	}
	if !st.Ready {
		return Registry{}, errors.New("indexer is not ready")
	}
	names, err := listNames(base)
	if err != nil {
		return Registry{}, err
	}
	reg := Registry{
		Network:       st.Network,
		Height:        st.Height,
		DurableHeight: st.DurableHeight,
		GeneratedAt:   time.Now().UTC().Truncate(time.Second),
		Names:         make([]Name, 0, len(names)),
		Peers:         []Peer{},
	}
	for _, n := range names {
		if err := xns.ValidName(n.Name); err != nil {
			return Registry{}, fmt.Errorf("indexer returned invalid name %q", n.Name)
		}
		onion, err := xns.OnionAddress(n.OwnerKey)
		if err != nil {
			return Registry{}, fmt.Errorf("name %s: %w", n.Name, err)
		}
		reg.Names = append(reg.Names, Name{
			Name:             n.Name,
			OwnerKey:         n.OwnerKey,
			OnionAddress:     onion,
			FirstClaimHeight: n.FirstClaimHeight,
			Finalized:        n.Finalized,
			SourceTxIDs:      n.SourceTxIDs,
		})
	}
	sort.Slice(reg.Names, func(i, j int) bool { return reg.Names[i].Name < reg.Names[j].Name })
	return reg, nil
}

// comparePeer checks the registry against another indexer. Only names that
// are finalized on at least one side are compared, so claims a few blocks
// old do not count as disagreements while the indexers catch up.
func comparePeer(peer string, reg Registry) Peer {
	base := strings.TrimRight(peer, "/")
	out := Peer{Indexer: peer}
	var st status
	if err := getJSON(base+"/status", &st); err != nil {
		out.Error = "unreachable"
		return out
	}
	if st.Network != reg.Network {
		out.Error = "different network: " + st.Network
		return out
	}
	if !st.Ready {
		out.Error = "still synchronizing"
		return out
	}
	theirs, err := listNames(base)
	if err != nil {
		out.Error = "unreachable"
		return out
	}
	type side struct {
		owner     string
		finalized bool
	}
	ours := make(map[string]side, len(reg.Names))
	for _, n := range reg.Names {
		ours[n.Name] = side{n.OwnerKey, n.Finalized}
	}
	other := make(map[string]side, len(theirs))
	for _, n := range theirs {
		other[n.Name] = side{n.OwnerKey, n.Finalized}
	}
	seen := make(map[string]bool)
	for _, m := range []map[string]side{ours, other} {
		for name := range m {
			if seen[name] {
				continue
			}
			seen[name] = true
			a, inA := ours[name]
			b, inB := other[name]
			if !a.finalized && !b.finalized {
				continue
			}
			out.Compared++
			if !inA || !inB || a.owner != b.owner {
				out.Mismatches = append(out.Mismatches, name)
			}
		}
	}
	sort.Strings(out.Mismatches)
	out.OK = true
	out.Height = st.Height
	return out
}

var explorers = map[string]string{
	"mainnet":  "https://xmrchain.net/tx/",
	"stagenet": "https://stagenet.xmrchain.net/tx/",
}

type namePage struct {
	Name     Name
	Reg      Registry
	SiteURL  string
	Explorer string
	Agree    int
	Disagree []string
}

func writeSite(out, siteURL string, reg Registry) error {
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	sub, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return err
	}
	if err := os.CopyFS(out, sub); err != nil {
		return err
	}
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "registry.json"), append(data, '\n'), 0o644); err != nil {
		return err
	}
	// .nojekyll stops GitHub Pages from running Jekyll over the files.
	if err := os.WriteFile(filepath.Join(out, ".nojekyll"), nil, 0o644); err != nil {
		return err
	}

	if err := writeNotFound(out, siteURL); err != nil {
		return err
	}

	tmpl, err := template.New("name").Funcs(template.FuncMap{
		"short": func(s string) string {
			if len(s) > 20 {
				return s[:10] + "…" + s[len(s)-8:]
			}
			return s
		},
		"pathEscape": url.PathEscape,
	}).Parse(nameTemplate)
	if err != nil {
		return err
	}
	for _, n := range reg.Names {
		page := namePage{Name: n, Reg: reg, SiteURL: siteURL, Explorer: explorers[reg.Network]}
		for _, p := range reg.Peers {
			if !p.OK {
				continue
			}
			if contains(p.Mismatches, n.Name) {
				page.Disagree = append(page.Disagree, p.Indexer)
			} else {
				page.Agree++
			}
		}
		dir := filepath.Join(out, "n", n.Name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		f, err := os.Create(filepath.Join(dir, "index.html"))
		if err != nil {
			return err
		}
		err = tmpl.Execute(f, page)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// writeNotFound writes 404.html. GitHub Pages serves it at any missing path,
// so it links its assets by absolute path under the site's base path.
func writeNotFound(out, siteURL string) error {
	base := "/"
	if siteURL != "" {
		u, err := url.Parse(siteURL)
		if err != nil {
			return fmt.Errorf("invalid --site-url: %w", err)
		}
		base = strings.TrimRight(u.Path, "/") + "/"
	}
	tmpl, err := template.New("404").Parse(notFoundTemplate)
	if err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(out, "404.html"))
	if err != nil {
		return err
	}
	err = tmpl.Execute(f, base)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
