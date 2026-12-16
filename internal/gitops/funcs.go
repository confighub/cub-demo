// Package gitops writes the GitOps rendition of a scenario: the repository a
// platform team would keep today, Helm charts and Kustomize overlays wired
// up by Argo CD, holding the same fleet the seeder creates in ConfigHub. See
// docs/gitops-export.md.
package gitops

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/confighub/cub-demo/internal/manifests"
	"github.com/confighub/cub-demo/internal/scenario"
)

// doc is one parsed Kubernetes resource.
type doc map[string]any

func (d doc) apiVersion() string { s, _ := d["apiVersion"].(string); return s }
func (d doc) kind() string       { s, _ := d["kind"].(string); return s }
func (d doc) meta(key string) string {
	m, _ := d["metadata"].(map[string]any)
	s, _ := m[key].(string)
	return s
}

// group returns the API group of the doc ("" for core).
func (d doc) group() (group, version string) {
	parts := strings.SplitN(d.apiVersion(), "/", 2)
	if len(parts) == 1 {
		return "", parts[0]
	}
	return parts[0], parts[1]
}

// typeString is the apiVersion/Kind form ConfigHub functions take as a
// resource-type argument.
func (d doc) typeString() string { return d.apiVersion() + "/" + d.kind() }

// parseDocs splits a multi-document manifest.
func parseDocs(data []byte) ([]doc, error) {
	var out []doc
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	for {
		var v any
		err := dec.Decode(&v)
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			return nil, err
		}
		m, ok := v.(map[string]any)
		if !ok || len(m) == 0 {
			continue
		}
		out = append(out, doc(m))
	}
	return out, nil
}

// unitsOf parses a simple unit where-clause: "Slug = 'x'" or
// "Slug IN ('a', 'b')". Empty selects every unit.
func unitsOf(where string, all []string) ([]string, error) {
	where = strings.TrimSpace(where)
	if where == "" {
		return all, nil
	}
	if m := slugEq.FindStringSubmatch(where); m != nil {
		return []string{m[1]}, nil
	}
	if m := slugIn.FindStringSubmatch(where); m != nil {
		var out []string
		for _, q := range strings.Split(m[1], ",") {
			out = append(out, strings.Trim(strings.TrimSpace(q), "'"))
		}
		return out, nil
	}
	return nil, fmt.Errorf("where %q: only Slug = '…' and Slug IN (…) can be exported", where)
}

var (
	slugEq = regexp.MustCompile(`^Slug\s*=\s*'([^']+)'$`)
	slugIn = regexp.MustCompile(`^Slug\s+IN\s*\(([^)]+)\)$`)
)

// patch is one Kustomize JSON 6902 patch against one resource.
type patch struct {
	Target map[string]string `yaml:"target"`
	Ops    []op              `yaml:"-"`
	Patch  string            `yaml:"patch"`
}

type op struct {
	Op    string `yaml:"op"`
	Path  string `yaml:"path"`
	Value any    `yaml:"value"`
}

// image is one Kustomize images: entry.
type image struct {
	Name    string `yaml:"name"`
	NewTag  string `yaml:"newTag,omitempty"`
	NewName string `yaml:"newName,omitempty"`
}

// edits is what a set of function calls amounts to in Kustomize terms.
type edits struct {
	Patches []patch
	Images  []image
}

func (e *edits) empty() bool { return len(e.Patches) == 0 && len(e.Images) == 0 }

// kustomizeEdits translates function calls, already rendered, into patches
// against the given unit documents. The functions are the four the scenarios
// use; anything else is refused by name so a scenario author sees it.
func kustomizeEdits(calls []scenario.FunctionCall, units map[string][]doc, order []string, ctx manifests.ArgContext) (*edits, error) {
	e := &edits{}
	for _, call := range calls {
		args, err := manifests.RenderArgs(call.Args, ctx)
		if err != nil {
			return nil, err
		}
		slugs, err := unitsOf(call.Where, order)
		if err != nil {
			return nil, err
		}
		for _, slug := range slugs {
			docs, ok := units[slug]
			if !ok {
				return nil, fmt.Errorf("%s: no unit %q", call.Function, slug)
			}
			for _, d := range docs {
				if err := e.apply(call.Function, args, d); err != nil {
					return nil, fmt.Errorf("%s on %s: %w", call.Function, slug, err)
				}
			}
		}
	}
	for i := range e.Patches {
		raw, _ := yaml.Marshal(e.Patches[i].Ops)
		e.Patches[i].Patch = strings.TrimRight(string(raw), "\n")
	}
	return e, nil
}

func (e *edits) apply(fn string, args []string, d doc) error {
	switch fn {
	case "set-replicas":
		if !hasPodTemplate(d) {
			return nil
		}
		n, err := strconv.Atoi(args[0])
		if err != nil {
			return fmt.Errorf("replicas %q", args[0])
		}
		e.add(d, op{Op: "add", Path: "/spec/replicas", Value: n})
	case "set-env-var":
		if !hasPodTemplate(d) || len(args) != 3 {
			return nil
		}
		containers := containersOf(d)
		for i, c := range containers {
			name, _ := c["name"].(string)
			if args[0] != "*" && args[0] != name {
				continue
			}
			env, _ := c["env"].([]any)
			found := false
			for j, ev := range env {
				em, _ := ev.(map[string]any)
				if em["name"] == args[1] {
					e.add(d, op{Op: "replace", Path: fmt.Sprintf("/spec/template/spec/containers/%d/env/%d/value", i, j), Value: args[2]})
					found = true
				}
			}
			if !found {
				e.add(d, op{Op: "add", Path: fmt.Sprintf("/spec/template/spec/containers/%d/env/-", i), Value: map[string]any{"name": args[1], "value": args[2]}})
			}
		}
	case "set-string-path":
		if len(args) != 3 || d.typeString() != args[0] {
			return nil
		}
		e.add(d, op{Op: "add", Path: pointer(args[1]), Value: args[2]})
	case "set-image-reference":
		if !hasPodTemplate(d) || len(args) != 2 {
			return nil
		}
		for _, c := range containersOf(d) {
			name, _ := c["name"].(string)
			if name != args[0] {
				continue
			}
			img, _ := c["image"].(string)
			repo := img
			if i := strings.LastIndex(img, ":"); i > strings.LastIndex(img, "/") {
				repo = img[:i]
			}
			if strings.HasPrefix(args[1], ":") {
				e.Images = append(e.Images, image{Name: repo, NewTag: args[1][1:]})
			} else {
				e.Images = append(e.Images, image{Name: repo, NewName: args[1]})
			}
		}
	default:
		return fmt.Errorf("function %s cannot be expressed as a Kustomize patch", fn)
	}
	return nil
}

// add appends an op to the patch targeting d, creating the patch on first use.
func (e *edits) add(d doc, o op) {
	group, version := d.group()
	target := map[string]string{"kind": d.kind(), "name": d.meta("name"), "version": version}
	if group != "" {
		target["group"] = group
	}
	if ns := d.meta("namespace"); ns != "" {
		target["namespace"] = ns
	}
	for i := range e.Patches {
		if sameTarget(e.Patches[i].Target, target) {
			e.Patches[i].Ops = append(e.Patches[i].Ops, o)
			return
		}
	}
	e.Patches = append(e.Patches, patch{Target: target, Ops: []op{o}})
}

func sameTarget(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func hasPodTemplate(d doc) bool {
	switch d.kind() {
	case "Deployment", "StatefulSet", "DaemonSet", "Job":
		return true
	}
	return false
}

func containersOf(d doc) []map[string]any {
	spec, _ := d["spec"].(map[string]any)
	tmpl, _ := spec["template"].(map[string]any)
	pspec, _ := tmpl["spec"].(map[string]any)
	raw, _ := pspec["containers"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, c := range raw {
		m, _ := c.(map[string]any)
		out = append(out, m)
	}
	return out
}

// pointer turns a dotted ConfigHub path into a JSON pointer.
func pointer(dotted string) string {
	var b strings.Builder
	for _, seg := range strings.Split(dotted, ".") {
		seg = strings.ReplaceAll(seg, "~", "~0")
		seg = strings.ReplaceAll(seg, "/", "~1")
		b.WriteString("/" + seg)
	}
	return b.String()
}

// binding maps one function shape onto a chart value.
type binding struct {
	Function string   `yaml:"function"`
	Args     []string `yaml:"args"`
	Key      string   `yaml:"key"`
	As       string   `yaml:"as"`
}

type bindingsFile struct {
	Bindings []binding `yaml:"bindings"`
}

// bind translates rendered function calls into chart values via the chart's
// bindings. Every call must bind; the result is a nested values map.
func bind(calls []scenario.FunctionCall, bindings []binding, ctx manifests.ArgContext) (map[string]any, error) {
	values := map[string]any{}
	for _, call := range calls {
		args, err := manifests.RenderArgs(call.Args, ctx)
		if err != nil {
			return nil, err
		}
		b, ok := matchBinding(call.Function, args, bindings)
		if !ok {
			return nil, fmt.Errorf("no chart value is bound to %s %s", call.Function, strings.Join(args, " "))
		}
		var v any = args[len(args)-1]
		switch b.As {
		case "int":
			n, err := strconv.Atoi(args[len(args)-1])
			if err != nil {
				return nil, fmt.Errorf("%s: %q is not an integer", call.Function, args[len(args)-1])
			}
			v = n
		case "image-tag":
			v = strings.TrimPrefix(args[len(args)-1], ":")
		}
		if prev, exists := lookupKey(values, b.Key); exists && fmt.Sprint(prev) != fmt.Sprint(v) {
			return nil, fmt.Errorf("value %s is set to both %v and %v", b.Key, prev, v)
		}
		setKey(values, b.Key, v)
	}
	return values, nil
}

func matchBinding(fn string, args []string, bindings []binding) (binding, bool) {
	for _, b := range bindings {
		if b.Function != fn || len(b.Args) > len(args)-1 {
			continue
		}
		ok := true
		for i, a := range b.Args {
			if args[i] != a {
				ok = false
			}
		}
		if ok {
			return b, true
		}
	}
	return binding{}, false
}

// setKey sets a dotted key in a nested map, creating maps on the way.
func setKey(m map[string]any, key string, v any) {
	parts := strings.Split(key, ".")
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	m[parts[len(parts)-1]] = v
}

func lookupKey(m map[string]any, key string) (any, bool) {
	parts := strings.Split(key, ".")
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			return nil, false
		}
		m = next
	}
	v, ok := m[parts[len(parts)-1]]
	return v, ok
}

// split separates the keys under global. (cluster-wide values) from the rest.
func split(values map[string]any) (global, rest map[string]any) {
	global = map[string]any{}
	rest = map[string]any{}
	for k, v := range values {
		if k == "global" {
			global[k] = v
		} else {
			rest[k] = v
		}
	}
	return global, rest
}

// mergeInto deep-merges src into dst, refusing conflicting scalars.
func mergeInto(dst, src map[string]any, what string) error {
	for k, v := range src {
		sv, isMap := v.(map[string]any)
		dv, dstIsMap := dst[k].(map[string]any)
		switch {
		case isMap && dstIsMap:
			if err := mergeInto(dv, sv, what+"."+k); err != nil {
				return err
			}
		case isMap:
			if _, exists := dst[k]; exists {
				return fmt.Errorf("%s.%s: map and scalar", what, k)
			}
			dst[k] = v
		default:
			if prev, exists := dst[k]; exists && fmt.Sprint(prev) != fmt.Sprint(v) {
				return fmt.Errorf("%s.%s: %v and %v", what, k, prev, v)
			}
			dst[k] = v
		}
	}
	return nil
}

// sortedKeys of a map.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
