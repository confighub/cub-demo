package gitops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/confighub/cub-demo/internal/scenario"
)

// Result is the comparison of one cluster directory with its deployment space.
type Result struct {
	Cluster, Component, Space string
	Rendered, Expected        int
	// Diffs are the differences, empty when the two agree. Err is a failure to
	// render or fetch.
	Diffs []string
	Err   error
}

// OK reports agreement.
func (r Result) OK() bool { return r.Err == nil && len(r.Diffs) == 0 }

// Fetch returns a deployment space's unit data by unit slug.
type Fetch func(space string) (map[string][]byte, error)

// Verify renders every cluster directory of the exported repository the way
// Argo CD would and compares the resources with the matching deployment
// space's units in the org.
func Verify(dir string, m *scenario.Model, fetch Fetch) ([]Result, error) {
	for _, tool := range []string{"kustomize", "helm"} {
		if _, err := exec.LookPath(tool); err != nil {
			return nil, fmt.Errorf("%s is needed on PATH to render the repository", tool)
		}
	}
	var results []Result
	for _, cm := range m.Components {
		for _, d := range cm.Deployments {
			sub := filepath.Join(dir, "clusters", d.Cluster.Name, cm.Name)
			if _, err := os.Stat(sub); err != nil {
				continue
			}
			r := Result{Cluster: d.Cluster.Name, Component: cm.Name, Space: d.Space}
			rendered, err := render(sub)
			if err != nil {
				r.Err = err
				results = append(results, r)
				continue
			}
			units, err := fetch(d.Space)
			if err != nil {
				r.Err = err
				results = append(results, r)
				continue
			}
			var expected []doc
			for _, slug := range sortedKeys(units) {
				docs, err := parseDocs(units[slug])
				if err != nil {
					r.Err = fmt.Errorf("unit %s: %w", slug, err)
					break
				}
				expected = append(expected, docs...)
			}
			if r.Err != nil {
				results = append(results, r)
				continue
			}
			r.Rendered, r.Expected = len(rendered), len(expected)
			r.Diffs = compare(rendered, expected)
			results = append(results, r)
		}
	}
	return results, nil
}

// render runs kustomize on one directory as Argo CD is configured to.
func render(dir string) ([]doc, error) {
	cmd := exec.Command("kustomize", "build", "--enable-helm", "--load-restrictor", "LoadRestrictionsNone", ".")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("kustomize build %s: %w\n%s", dir, err, strings.TrimSpace(stderr.String()))
	}
	return parseDocs(stdout.Bytes())
}

func key(d doc) string {
	return fmt.Sprintf("%s/%s %s/%s", d.apiVersion(), d.kind(), d.meta("namespace"), d.meta("name"))
}

// compare lists the differences between two resource sets, by resource key
// and then by path inside the resource.
func compare(rendered, expected []doc) []string {
	got := map[string]doc{}
	for _, d := range rendered {
		got[key(d)] = d
	}
	want := map[string]doc{}
	for _, d := range expected {
		want[key(d)] = d
	}
	var diffs []string
	for _, k := range sortedKeys(want) {
		g, ok := got[k]
		if !ok {
			diffs = append(diffs, k+": missing from the rendered output")
			continue
		}
		diffs = append(diffs, diffValues(k, normalize(g), normalize(want[k]))...)
	}
	for _, k := range sortedKeys(got) {
		if _, ok := want[k]; !ok {
			diffs = append(diffs, k+": rendered, not in the space")
		}
	}
	return diffs
}

// normalize puts a document through JSON so numbers and nested types compare
// by value.
func normalize(d doc) any {
	raw, _ := json.Marshal(d)
	var v any
	_ = json.Unmarshal(raw, &v)
	return v
}

func diffValues(path string, got, want any) []string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: rendered %s, space has a map", path, short(got))}
		}
		var out []string
		keys := map[string]bool{}
		for k := range w {
			keys[k] = true
		}
		for k := range g {
			keys[k] = true
		}
		names := make([]string, 0, len(keys))
		for k := range keys {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			gv, gok := g[k]
			wv, wok := w[k]
			switch {
			case !gok:
				out = append(out, fmt.Sprintf("%s.%s: missing from the rendered output (space: %s)", path, k, short(wv)))
			case !wok:
				out = append(out, fmt.Sprintf("%s.%s: rendered %s, not in the space", path, k, short(gv)))
			default:
				out = append(out, diffValues(path+"."+k, gv, wv)...)
			}
		}
		return out
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return []string{fmt.Sprintf("%s: rendered %s, space %s", path, short(got), short(want))}
		}
		var out []string
		for i := range w {
			out = append(out, diffValues(fmt.Sprintf("%s[%d]", path, i), g[i], w[i])...)
		}
		return out
	default:
		if !reflect.DeepEqual(got, want) {
			return []string{fmt.Sprintf("%s: rendered %s, space %s", path, short(got), short(want))}
		}
		return nil
	}
}

func short(v any) string {
	raw, _ := json.Marshal(v)
	s := string(raw)
	if len(s) > 60 {
		s = s[:57] + "..."
	}
	return s
}
