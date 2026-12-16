package gitops

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/confighub/cub-demo/internal/scenario"
)

func starter(t *testing.T) (fs.FS, *scenario.Bundle, *scenario.Model) {
	t.Helper()
	root := os.DirFS("../..")
	b, err := scenario.Load(root, "starter")
	if err != nil {
		t.Fatal(err)
	}
	m, err := scenario.Expand(b)
	if err != nil {
		t.Fatal(err)
	}
	assets, err := fs.Sub(root, "manifests/gitops")
	if err != nil {
		t.Fatal(err)
	}
	return assets, b, m
}

func TestStarterTree(t *testing.T) {
	assets, b, m := starter(t)
	files, err := Tree(assets, b, m, State{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"README.md", "argocd/applicationset.yaml", "scripts/render.sh",
		"charts/meridian-service/Chart.yaml", "charts/checkout/templates/ingress.yaml",
		"apps/storefront/values.yaml", "apps/storefront/values-prod.yaml",
		"platform/cert-manager/base/kustomization.yaml", "platform/cert-manager/overlays/dev/kustomization.yaml",
		"clusters/us-east-prod1/values.yaml", "clusters/us-east-prod1/catalog-api/kustomization.yaml",
		"clusters/eu-west-payments-prod1/checkout/kustomization.yaml",
	} {
		if _, ok := files[p]; !ok {
			t.Errorf("missing %s", p)
		}
	}
	if _, ok := files["clusters/eu-west-payments-prod1/storefront/kustomization.yaml"]; ok {
		t.Error("storefront is not placed on the payments cluster")
	}
	// The in-flight change order shows as the dev overlay's image, and prod stays.
	dev := string(files["platform/cert-manager/overlays/dev/kustomization.yaml"])
	if !strings.Contains(dev, "newTag: v1.17.2") {
		t.Errorf("dev overlay lacks the cert-manager bump:\n%s", dev)
	}
	if prod := string(files["platform/cert-manager/overlays/prod/kustomization.yaml"]); strings.Contains(prod, "v1.17.2") {
		t.Errorf("prod overlay carries the in-flight bump:\n%s", prod)
	}
	// The one cluster override is a patch in its cluster directory, with the note.
	k := string(files["clusters/us-east-prod1/catalog-api/kustomization.yaml"])
	for _, want := range []string{"INC-2311", "/spec/template/spec/containers/0/resources/limits/memory", "value: 2Gi", "values-prod.yaml"} {
		if !strings.Contains(k, want) {
			t.Errorf("us-east-prod1/catalog-api lacks %q:\n%s", want, k)
		}
	}
	if other := string(files["clusters/us-east-prod2/catalog-api/kustomization.yaml"]); strings.Contains(other, "2Gi") {
		t.Error("the override leaked to us-east-prod2")
	}
	// Class values bind the class policy; the region lands in the cluster file.
	prod := string(files["apps/catalog-api/values-prod.yaml"])
	for _, want := range []string{"replicaCount: 3", "logLevel: warn", "cpu: 1000m", "instanceClass: db.r6g.large"} {
		if !strings.Contains(prod, want) {
			t.Errorf("values-prod.yaml lacks %q:\n%s", want, prod)
		}
	}
	if eu := string(files["clusters/eu-west-dev1/values.yaml"]); !strings.Contains(eu, "region: eu-west-1") {
		t.Errorf("eu-west-dev1 values lack the region:\n%s", eu)
	}
	// Storefront takes the chart's default issuer: its values do not name one.
	if sf := string(files["apps/storefront/values.yaml"]); strings.Contains(sf, "letsencrypt") {
		t.Error("storefront values name the issuer")
	}
}

func TestStateFilters(t *testing.T) {
	assets, b, m := starter(t)
	files, err := Tree(assets, b, m, State{
		Components: map[string]bool{"cert-manager": true},
		Clusters:   map[string]bool{"us-east-dev1": true},
		Versions:   map[string]string{"cert-manager": "v1.15.9"},
		NoVariants: true, NoStories: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["clusters/us-east-prod1/cert-manager/kustomization.yaml"]; ok {
		t.Error("prod cluster present")
	}
	if _, ok := files["apps/storefront/values.yaml"]; ok {
		t.Error("storefront present")
	}
	if base := string(files["platform/cert-manager/base/controller.yaml"]); !strings.Contains(base, "cert-manager-controller:v1.15.9") {
		t.Error("version override not rendered into the base")
	}
	if dev := string(files["platform/cert-manager/overlays/dev/kustomization.yaml"]); strings.Contains(dev, "images:") {
		t.Error("story applied with NoStories")
	}
}

func TestStepsEndAtOpeningState(t *testing.T) {
	assets, b, m := starter(t)
	st := State{Components: map[string]bool{}, Clusters: map[string]bool{}, Versions: map[string]string{}, NoVariants: true, NoStories: true}
	all := steps(m)
	if len(all) < 10 {
		t.Fatalf("only %d steps", len(all))
	}
	for i := 1; i < len(all); i++ {
		if all[i].age > all[i-1].age {
			t.Errorf("step %d (%s) is older than step %d", i, all[i].message, i-1)
		}
	}
	for _, s := range all {
		s.apply(&st)
	}
	last, err := Tree(assets, b, m, st)
	if err != nil {
		t.Fatal(err)
	}
	opening, err := Tree(assets, b, m, State{})
	if err != nil {
		t.Fatal(err)
	}
	if len(last) != len(opening) {
		t.Fatalf("history ends with %d files, opening state has %d", len(last), len(opening))
	}
	for p, data := range opening {
		if string(last[p]) != string(data) {
			t.Errorf("%s differs between the end of the history and the opening state", p)
		}
	}
}

func TestBack(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		n        int
	}{
		{"3.4.2", "3.4.1", 1}, {"3.4.2", "3.3.9", 3}, {"v1.16.1", "v1.15.8", 3}, {"1.0.0", "1.0.0", 1}, {"latest", "latest", 2},
	} {
		if got := back(tc.in, tc.n); got != tc.want {
			t.Errorf("back(%s, %d) = %s, want %s", tc.in, tc.n, got, tc.want)
		}
	}
}

func TestUnitsOf(t *testing.T) {
	all := []string{"a", "b", "c"}
	if got, _ := unitsOf("", all); len(got) != 3 {
		t.Error("empty where should select all")
	}
	if got, _ := unitsOf("Slug = 'b'", all); len(got) != 1 || got[0] != "b" {
		t.Errorf("Slug = : %v", got)
	}
	if got, _ := unitsOf("Slug IN ('a', 'c')", all); len(got) != 2 || got[1] != "c" {
		t.Errorf("Slug IN: %v", got)
	}
	if _, err := unitsOf("Labels.X = 'y'", all); err == nil {
		t.Error("unsupported where accepted")
	}
}

func TestPointer(t *testing.T) {
	if got := pointer("metadata.annotations.cert-manager.io/cluster-issuer"); got != "/metadata/annotations/cert-manager/io~1cluster-issuer" {
		t.Errorf("pointer: %s", got)
	}
}
