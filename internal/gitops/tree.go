package gitops

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"text/template"

	"gopkg.in/yaml.v3"

	"github.com/confighub/cub-demo/internal/manifests"
	"github.com/confighub/cub-demo/internal/scenario"
)

// State is the point in the fleet's history a tree is rendered at. The zero
// value is the scenario as "cub demo up" seeds it.
type State struct {
	// Components and Clusters limit the tree to the named ones; nil means all.
	Components map[string]bool
	Clusters   map[string]bool
	// Versions overrides a component's version value (its image tag).
	Versions map[string]string
	// NoVariants leaves out the perVariant overrides; NoStories the in-flight
	// change orders.
	NoVariants bool
	NoStories  bool
}

func (st State) has(set map[string]bool, name string) bool {
	return set == nil || set[name]
}

// RepoURL is the fictional origin the ApplicationSet points at.
func RepoURL(s *scenario.Scenario) string {
	return fmt.Sprintf("https://git.%s/platform/fleet.git", s.Domain)
}

// Tree renders the repository at a state: path → content. assets is the
// manifests/gitops directory (charts and repo templates).
func Tree(assets fs.FS, b *scenario.Bundle, m *scenario.Model, st State) (map[string][]byte, error) {
	t := &tree{assets: assets, b: b, m: m, st: st, files: map[string][]byte{}, globals: map[string]map[string]any{}, charts: map[string]bool{}}
	var missing []string
	for _, cm := range m.Components {
		if cm.HasManifests && cm.Spec.Gitops == nil {
			missing = append(missing, cm.Name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("no gitops: section in component.yaml for %s; the export needs one per component (docs/gitops-export.md)", strings.Join(missing, ", "))
	}
	for _, c := range m.Clusters {
		if st.has(st.Clusters, c.Name) {
			t.globals[c.Name] = map[string]any{"global": map[string]any{"cluster": c.Name, "environment": c.Class}}
		}
	}
	for _, cm := range m.Components {
		if !cm.HasManifests || !st.has(st.Components, cm.Name) {
			continue
		}
		var err error
		if cm.Spec.Gitops.Kustomize {
			err = t.kustomizeComponent(cm)
		} else {
			err = t.helmComponent(cm)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", cm.Name, err)
		}
	}
	for name, g := range t.globals {
		t.writeYAML(path.Join("clusters", name, "values.yaml"), g,
			"# Facts about this cluster, read by every chart released to it.\n")
	}
	for chart := range t.charts {
		if err := t.copyChart(chart); err != nil {
			return nil, err
		}
	}
	if err := t.repoFiles(); err != nil {
		return nil, err
	}
	return t.files, nil
}

type tree struct {
	assets fs.FS
	b      *scenario.Bundle
	m      *scenario.Model
	st     State
	files  map[string][]byte
	// globals are the cluster-wide values per present cluster.
	globals map[string]map[string]any
	charts  map[string]bool
}

// rendered is a component's root base as documents, by unit slug, with the
// unit order and file names.
type rendered struct {
	order []string
	files map[string]string
	docs  map[string][]doc
	raw   map[string][]byte
}

func (t *tree) render(cm *scenario.ComponentModel) (*rendered, error) {
	values := map[string]string{}
	for k, v := range cm.Spec.Values {
		values[k] = v
	}
	if v, ok := t.st.Versions[cm.Name]; ok {
		values["version"] = v
	}
	r := &rendered{files: map[string]string{}, docs: map[string][]doc{}, raw: map[string][]byte{}}
	add := func(slug, file string, data []byte) error {
		docs, err := parseDocs(data)
		if err != nil {
			return fmt.Errorf("unit %s: %w", slug, err)
		}
		r.order = append(r.order, slug)
		r.files[slug] = file
		r.docs[slug] = docs
		r.raw[slug] = data
		return nil
	}
	for _, u := range cm.Spec.Units {
		data, err := manifests.RenderUnitWith(t.b, cm.Name, u, values)
		if err != nil {
			return nil, err
		}
		if err := add(u.Slug, u.File, data); err != nil {
			return nil, err
		}
	}
	for _, e := range cm.External {
		data, err := manifests.RenderExternal(t.b, cm.Name, e)
		if err != nil {
			return nil, err
		}
		if err := add(e.Name, e.Name+".yaml", data); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// storyCalls are the in-flight change orders' functions as they stand on a
// class: applied to the classes the change order has landed on.
func (t *tree) storyCalls(cm *scenario.ComponentModel, class string) []scenario.FunctionCall {
	if t.st.NoStories {
		return nil
	}
	var out []scenario.FunctionCall
	for _, co := range t.m.Scenario.Workflows.ChangeOrders {
		if co.Component != cm.Name || co.LandedThrough == "bases" {
			continue
		}
		landed := false
		for _, c := range t.m.Scenario.Classes {
			if c.Name == class {
				landed = true
			}
			if c.Name == co.LandedThrough {
				break
			}
		}
		if landed {
			out = append(out, scenario.FunctionCall{Function: co.Function, Args: co.Args, Where: fmt.Sprintf("Slug = '%s'", co.Unit)})
		}
	}
	return out
}

// regionCalls are the per-region functions plus the generated one that points
// each cloud resource at the deployment's region (as the seeder does).
func (t *tree) regionCalls(cm *scenario.ComponentModel) []scenario.FunctionCall {
	calls := append([]scenario.FunctionCall{}, cm.Spec.PerRegion...)
	kinds := map[string][]string{}
	for _, e := range cm.External {
		kinds[e.Kind] = append(kinds[e.Kind], "'"+e.Name+"'")
	}
	for _, kind := range sortedKeys(kinds) {
		calls = append(calls, scenario.FunctionCall{
			Function: "set-string-path",
			Args:     []string{manifests.ExternalResourceTypes[kind], "spec.forProvider.region", "{{.Region.ProviderRegion}}"},
			Where:    fmt.Sprintf("Slug IN (%s)", strings.Join(kinds[kind], ", ")),
		})
	}
	return calls
}

func (t *tree) class(name string) scenario.Class {
	for _, c := range t.m.Scenario.Classes {
		if c.Name == name {
			return c
		}
	}
	return scenario.Class{}
}

func (t *tree) region(name string) scenario.Region {
	for _, r := range t.m.Scenario.Regions {
		if r.Name == name {
			return r
		}
	}
	return scenario.Region{}
}

func (t *tree) deployments(cm *scenario.ComponentModel) []*scenario.Deployment {
	var out []*scenario.Deployment
	for _, d := range cm.Deployments {
		if t.st.has(t.st.Clusters, d.Cluster.Name) {
			out = append(out, d)
		}
	}
	return out
}

// kustomization is the file Kustomize reads, in the field order people write.
type kustomization struct {
	APIVersion  string       `yaml:"apiVersion"`
	Kind        string       `yaml:"kind"`
	Resources   []string     `yaml:"resources,omitempty"`
	HelmGlobals *helmGlobals `yaml:"helmGlobals,omitempty"`
	HelmCharts  []helmChart  `yaml:"helmCharts,omitempty"`
	Images      []image      `yaml:"images,omitempty"`
	Patches     []patch      `yaml:"patches,omitempty"`
}

type helmGlobals struct {
	ChartHome string `yaml:"chartHome"`
}

type helmChart struct {
	Name                  string   `yaml:"name"`
	ReleaseName           string   `yaml:"releaseName"`
	Namespace             string   `yaml:"namespace"`
	ValuesFile            string   `yaml:"valuesFile"`
	AdditionalValuesFiles []string `yaml:"additionalValuesFiles,omitempty"`
}

func newKustomization() kustomization {
	return kustomization{APIVersion: "kustomize.config.k8s.io/v1beta1", Kind: "Kustomization"}
}

// kustomizeComponent writes a platform component: base, class overlays and
// the cluster directories pointing at them.
func (t *tree) kustomizeComponent(cm *scenario.ComponentModel) error {
	r, err := t.render(cm)
	if err != nil {
		return err
	}
	base := path.Join("platform", cm.Name, "base")
	k := newKustomization()
	for _, slug := range r.order {
		t.files[path.Join(base, r.files[slug])] = r.raw[slug]
		k.Resources = append(k.Resources, r.files[slug])
	}
	t.writeYAML(path.Join(base, "kustomization.yaml"), k, "")

	for _, cb := range cm.ClassBases {
		calls := append(append([]scenario.FunctionCall{}, cm.Spec.PerClass[cb.Class]...), t.storyCalls(cm, cb.Class)...)
		e, err := kustomizeEdits(calls, r.docs, r.order, manifests.ArgContext{Scenario: t.m.Scenario, Class: t.class(cb.Class)})
		if err != nil {
			return fmt.Errorf("class %s: %w", cb.Class, err)
		}
		k := newKustomization()
		k.Resources = []string{"../../base"}
		k.Images, k.Patches = e.Images, e.Patches
		t.writeYAML(path.Join("platform", cm.Name, "overlays", cb.Class, "kustomization.yaml"), k,
			fmt.Sprintf("# %s as it runs in %s.\n", cm.Name, cb.Class))
	}

	for _, d := range t.deployments(cm) {
		ctx := manifests.ArgContext{Scenario: t.m.Scenario, Class: t.class(d.Class), Region: t.region(d.Cluster.Region), Cluster: d.Cluster}
		calls := append(append([]scenario.FunctionCall{}, t.regionCalls(cm)...), cm.Spec.PerCluster...)
		if !t.st.NoVariants {
			calls = append(calls, cm.Spec.PerVariant[d.Cluster.Name]...)
		}
		e, err := kustomizeEdits(calls, r.docs, r.order, ctx)
		if err != nil {
			return fmt.Errorf("cluster %s: %w", d.Cluster.Name, err)
		}
		k := newKustomization()
		k.Resources = []string{path.Join("../../../platform", cm.Name, "overlays", d.Class)}
		k.Images, k.Patches = e.Images, e.Patches
		t.writeYAML(path.Join("clusters", d.Cluster.Name, cm.Name, "kustomization.yaml"), k, t.variantNote(cm, d))
	}
	return nil
}

// helmComponent writes an application: its values files per environment and
// the cluster directories releasing the chart with them.
func (t *tree) helmComponent(cm *scenario.ComponentModel) error {
	g := cm.Spec.Gitops
	bindings, err := t.bindings(g.Chart)
	if err != nil {
		return err
	}
	t.charts[g.Chart] = true
	r, err := t.render(cm)
	if err != nil {
		return err
	}
	values := map[string]string{}
	for k, v := range cm.Spec.Values {
		values[k] = v
	}
	if v, ok := t.st.Versions[cm.Name]; ok {
		values["version"] = v
	}
	app, err := renderValues(g.Values, manifests.Context{Scenario: t.m.Scenario, Component: cm.Name, Values: values})
	if err != nil {
		return err
	}
	appDir := path.Join("apps", cm.Name)
	t.writeYAML(path.Join(appDir, "values.yaml"), app, fmt.Sprintf("# %s on the %s chart. Per-environment settings are in values-<env>.yaml.\n", cm.Name, g.Chart))

	classFiles := map[string]bool{}
	for _, cb := range cm.ClassBases {
		calls := append(append([]scenario.FunctionCall{}, cm.Spec.PerClass[cb.Class]...), t.storyCalls(cm, cb.Class)...)
		if len(calls) == 0 {
			continue
		}
		v, err := bind(calls, bindings, manifests.ArgContext{Scenario: t.m.Scenario, Class: t.class(cb.Class)})
		if err != nil {
			return fmt.Errorf("class %s: %w", cb.Class, err)
		}
		t.writeYAML(path.Join(appDir, "values-"+cb.Class+".yaml"), v, "")
		classFiles[cb.Class] = true
	}

	for _, d := range t.deployments(cm) {
		ctx := manifests.ArgContext{Scenario: t.m.Scenario, Class: t.class(d.Class), Region: t.region(d.Cluster.Region), Cluster: d.Cluster}
		calls := append(append([]scenario.FunctionCall{}, t.regionCalls(cm)...), cm.Spec.PerCluster...)
		v, err := bind(calls, bindings, ctx)
		if err != nil {
			return fmt.Errorf("cluster %s: %w", d.Cluster.Name, err)
		}
		global, local := split(v)
		if err := mergeInto(t.globals[d.Cluster.Name], global, "clusters/"+d.Cluster.Name+"/values.yaml"); err != nil {
			return err
		}
		dir := path.Join("clusters", d.Cluster.Name, cm.Name)
		chart := helmChart{
			Name: g.Chart, ReleaseName: cm.Name, Namespace: cm.Name,
			ValuesFile: path.Join("../../../apps", cm.Name, "values.yaml"),
		}
		if classFiles[d.Class] {
			chart.AdditionalValuesFiles = append(chart.AdditionalValuesFiles, path.Join("../../../apps", cm.Name, "values-"+d.Class+".yaml"))
		}
		chart.AdditionalValuesFiles = append(chart.AdditionalValuesFiles, "../values.yaml")
		if len(local) > 0 {
			t.writeYAML(path.Join(dir, "values.yaml"), local, "")
			chart.AdditionalValuesFiles = append(chart.AdditionalValuesFiles, "values.yaml")
		}
		k := newKustomization()
		k.HelmGlobals = &helmGlobals{ChartHome: "../../../charts"}
		k.HelmCharts = []helmChart{chart}
		if !t.st.NoVariants {
			e, err := kustomizeEdits(cm.Spec.PerVariant[d.Cluster.Name], r.docs, r.order, ctx)
			if err != nil {
				return fmt.Errorf("cluster %s: %w", d.Cluster.Name, err)
			}
			k.Images, k.Patches = e.Images, e.Patches
		}
		t.writeYAML(path.Join(dir, "kustomization.yaml"), k, t.variantNote(cm, d))
	}
	return nil
}

// variantNote is the comment above a cluster kustomization that carries a
// perVariant override.
func (t *tree) variantNote(cm *scenario.ComponentModel, d *scenario.Deployment) string {
	if t.st.NoVariants || len(cm.Spec.PerVariant[d.Cluster.Name]) == 0 {
		return ""
	}
	note := cm.Spec.Gitops.Notes[d.Cluster.Name]
	if note == "" {
		return "# Cluster-specific override; see the patch.\n"
	}
	return "# " + note + "\n"
}

func (t *tree) bindings(chart string) ([]binding, error) {
	raw, err := fs.ReadFile(t.assets, path.Join("charts", chart, "bindings.yaml"))
	if err != nil {
		return nil, fmt.Errorf("chart %q has no bindings.yaml under manifests/gitops/charts", chart)
	}
	var f bindingsFile
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("chart %s bindings: %w", chart, err)
	}
	return f.Bindings, nil
}

func (t *tree) copyChart(chart string) error {
	root := path.Join("charts", chart, "chart")
	return fs.WalkDir(t.assets, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("chart %s: %w", chart, err)
		}
		if d.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(t.assets, p)
		if err != nil {
			return err
		}
		t.files[path.Join("charts", chart, strings.TrimPrefix(p, root+"/"))] = data
		return nil
	})
}

// repoContext is what the repo-level templates see.
type repoContext struct {
	Scenario     *scenario.Scenario
	RepoURL      string
	ClassNames   []string
	Clusters     []*scenario.Cluster
	Components   []componentRow
	FirstCluster string
	FirstHelmApp string
}

type componentRow struct {
	Name, Owner, Kind, Where string
}

func (t *tree) repoFiles() error {
	ctx := repoContext{Scenario: t.m.Scenario, RepoURL: RepoURL(t.m.Scenario)}
	for _, c := range t.m.Scenario.Classes {
		ctx.ClassNames = append(ctx.ClassNames, c.Name)
	}
	for _, c := range t.m.Clusters {
		if t.st.has(t.st.Clusters, c.Name) {
			ctx.Clusters = append(ctx.Clusters, c)
		}
	}
	if len(ctx.Clusters) > 0 {
		ctx.FirstCluster = ctx.Clusters[0].Name
	}
	for _, cm := range t.m.Components {
		if !cm.HasManifests || !t.st.has(t.st.Components, cm.Name) {
			continue
		}
		row := componentRow{Name: cm.Name, Owner: cm.Owner}
		if cm.Spec.Gitops.Kustomize {
			row.Kind = "Kustomize base, `platform/" + cm.Name + "`"
		} else {
			row.Kind = "Helm, chart `" + cm.Spec.Gitops.Chart + "`, values in `apps/" + cm.Name + "`"
			if ctx.FirstHelmApp == "" {
				for _, d := range t.deployments(cm) {
					if d.Cluster.Name == ctx.FirstCluster {
						ctx.FirstHelmApp = cm.Name
					}
				}
			}
		}
		n := len(t.deployments(cm))
		row.Where = fmt.Sprintf("%d clusters", n)
		if n == len(ctx.Clusters) {
			row.Where = "every cluster"
		}
		ctx.Components = append(ctx.Components, row)
	}
	if ctx.FirstHelmApp == "" && len(ctx.Components) > 0 {
		ctx.FirstHelmApp = ctx.Components[0].Name
	}
	funcs := template.FuncMap{"join": strings.Join}
	return fs.WalkDir(t.assets, "repo", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		raw, err := fs.ReadFile(t.assets, p)
		if err != nil {
			return err
		}
		tmpl, err := template.New(p).Delims("[[", "]]").Funcs(funcs).Option("missingkey=error").Parse(string(raw))
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		var out bytes.Buffer
		if err := tmpl.Execute(&out, ctx); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		t.files[strings.TrimPrefix(p, "repo/")] = out.Bytes()
		return nil
	})
}

// renderValues runs every string in a gitops: values tree through the
// manifest template context.
func renderValues(v any, ctx manifests.Context) (any, error) {
	switch x := v.(type) {
	case string:
		if !strings.Contains(x, "{{") {
			return x, nil
		}
		tmpl, err := template.New("value").Option("missingkey=error").Parse(x)
		if err != nil {
			return nil, err
		}
		var out bytes.Buffer
		if err := tmpl.Execute(&out, ctx); err != nil {
			return nil, err
		}
		return out.String(), nil
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			r, err := renderValues(e, ctx)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			m[k] = r
		}
		return m, nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			r, err := renderValues(e, ctx)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	default:
		return v, nil
	}
}

// writeYAML stores a file as YAML, with an optional comment header.
func (t *tree) writeYAML(p string, v any, header string) {
	var buf bytes.Buffer
	buf.WriteString(header)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		panic(err) // only our own structs and maps come through here
	}
	enc.Close()
	t.files[p] = buf.Bytes()
}

// Paths lists a tree's files in order.
func Paths(files map[string][]byte) []string {
	out := sortedKeys(files)
	sort.Strings(out)
	return out
}
