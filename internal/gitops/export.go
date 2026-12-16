package gitops

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/confighub/cub-demo/internal/scenario"
)

// Options for Export.
type Options struct {
	// Dir is the repository to write; it must not exist or be empty.
	Dir string
	// History commits the repository's past as well: the fleet built up over
	// two years, one commit per step, ending at the scenario's opening state.
	// Without it the directory holds the files and no .git.
	History bool
	// Now anchors the history's dates.
	Now time.Time
	Out io.Writer
}

// Export writes the GitOps rendition of the scenario. assets is the
// manifests/gitops directory.
func Export(assets fs.FS, b *scenario.Bundle, m *scenario.Model, opts Options) error {
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	if err := emptyDir(opts.Dir); err != nil {
		return err
	}
	// The opening state first, whatever is asked for: a scenario that cannot
	// be exported fails here by name, before any history is written.
	files, err := Tree(assets, b, m, State{})
	if err != nil {
		return err
	}
	if !opts.History {
		if err := writeFiles(opts.Dir, files); err != nil {
			return err
		}
		fmt.Fprintf(opts.Out, "wrote %d files to %s\n", len(files), opts.Dir)
		return nil
	}

	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git is needed to write the history (or pass --no-history)")
	}
	if err := git(opts.Dir, nil, "init", "-q", "-b", "main"); err != nil {
		return err
	}
	st := State{Components: map[string]bool{}, Clusters: map[string]bool{}, Versions: map[string]string{}, NoVariants: true, NoStories: true}
	commits := 0
	for _, s := range steps(m) {
		s.apply(&st)
		files, err := Tree(assets, b, m, st)
		if err != nil {
			return fmt.Errorf("%s: %w", s.message, err)
		}
		if err := clearDir(opts.Dir); err != nil {
			return err
		}
		if err := writeFiles(opts.Dir, files); err != nil {
			return err
		}
		if err := git(opts.Dir, nil, "add", "-A"); err != nil {
			return err
		}
		if exec.Command("git", "-C", opts.Dir, "diff", "--cached", "--quiet").Run() == nil {
			continue // nothing changed at this step
		}
		when := opts.Now.Add(-s.age).Format(time.RFC3339)
		env := []string{"GIT_AUTHOR_DATE=" + when, "GIT_COMMITTER_DATE=" + when}
		author := fmt.Sprintf("%s <%s@%s>", s.author, s.author, m.Scenario.Domain)
		if err := git(opts.Dir, env, "-c", "user.name="+s.author, "-c", "user.email="+s.author+"@"+m.Scenario.Domain,
			"commit", "-q", "--author="+author, "-m", s.message); err != nil {
			return err
		}
		commits++
		fmt.Fprintf(opts.Out, "  %s  %s\n", opts.Now.Add(-s.age).Format("2006-01-02"), s.message)
	}
	fmt.Fprintf(opts.Out, "wrote %s: %d commits on main\n", opts.Dir, commits)
	return nil
}

// step is one commit of the synthesized history.
type step struct {
	age     time.Duration
	author  string
	message string
	apply   func(st *State)
}

const day = 24 * time.Hour

// steps lays out the fleet's past from the scenario: the platform stack on
// the first class's clusters, the remaining clusters, each workload onboarded
// three versions ago and bumped since, the cluster overrides, and finally the
// in-flight change orders. Oldest first.
func steps(m *scenario.Model) []step {
	s := m.Scenario
	owner := func(cm *scenario.ComponentModel) string {
		if cm.Owner == "" {
			return "platform-team"
		}
		return cm.Owner
	}
	var platform, workloads []*scenario.ComponentModel
	for _, cm := range m.Components {
		if !cm.HasManifests {
			continue
		}
		if cm.Layer == "platform" {
			platform = append(platform, cm)
		} else {
			workloads = append(workloads, cm)
		}
	}
	var out []step

	firstClass := ""
	if len(s.Classes) > 0 {
		firstClass = s.Classes[0].Name
	}
	var names []string
	for _, cm := range platform {
		names = append(names, cm.Name)
	}
	out = append(out, step{age: 730 * day, author: "platform-team",
		message: fmt.Sprintf("Platform stack on the %s clusters: %s", firstClass, strings.Join(names, ", ")),
		apply: func(st *State) {
			for _, cm := range platform {
				st.Components[cm.Name] = true
				if v := cm.Spec.Values["version"]; v != "" {
					st.Versions[cm.Name] = back(v, 3)
				}
			}
			for _, c := range m.Clusters {
				if c.Class == firstClass {
					st.Clusters[c.Name] = true
				}
			}
		}})
	var rest []string
	for _, c := range s.Classes[1:] {
		rest = append(rest, c.Name)
	}
	out = append(out, step{age: 700 * day, author: "platform-team",
		message: fmt.Sprintf("Add the %s clusters", strings.Join(rest, " and ")),
		apply: func(st *State) {
			for _, c := range m.Clusters {
				st.Clusters[c.Name] = true
			}
		}})

	for i, cm := range workloads {
		cm := cm
		msg := cm.Name + ": add"
		if cm.Spec.Gitops != nil && cm.Spec.Gitops.Chart != "" {
			msg = fmt.Sprintf("%s: onboard on the %s chart", cm.Name, cm.Spec.Gitops.Chart)
		}
		out = append(out, step{age: 640*day - time.Duration(i)*80*day, author: owner(cm), message: msg,
			apply: func(st *State) {
				st.Components[cm.Name] = true
				if v := cm.Spec.Values["version"]; v != "" {
					st.Versions[cm.Name] = back(v, 3)
				}
			}})
	}

	all := append(append([]*scenario.ComponentModel{}, platform...), workloads...)
	for round := 1; round <= 3; round++ {
		base := []time.Duration{0, 330 * day, 200 * day, 40 * day}[round]
		for i, cm := range all {
			cm := cm
			v := cm.Spec.Values["version"]
			if v == "" {
				continue
			}
			version := back(v, 3-round)
			out = append(out, step{age: base - time.Duration(i)*9*day, author: owner(cm),
				message: fmt.Sprintf("%s %s", cm.Name, version),
				apply:   func(st *State) { st.Versions[cm.Name] = version }})
		}
	}

	var overrides []string
	for _, cm := range all {
		for _, cluster := range sortedKeys(cm.Spec.PerVariant) {
			note := ""
			if cm.Spec.Gitops != nil {
				note = cm.Spec.Gitops.Notes[cluster]
			}
			if note == "" {
				note = "cluster-specific override"
			}
			overrides = append(overrides, fmt.Sprintf("%s on %s: %s", cm.Name, cluster, note))
		}
	}
	if len(overrides) > 0 {
		out = append(out, step{age: 150 * day, author: "platform-team", message: strings.Join(overrides, "\n\n"),
			apply: func(st *State) { st.NoVariants = false }})
	}

	if !s.Workflows.Disabled && len(s.Workflows.ChangeOrders) > 0 {
		var msgs []string
		author := "platform-team"
		for _, co := range s.Workflows.ChangeOrders {
			for _, cm := range all {
				if cm.Name == co.Component {
					author = owner(cm)
				}
			}
			msgs = append(msgs, fmt.Sprintf("%s (%s first)", co.Description, co.LandedThrough))
		}
		out = append(out, step{age: 3 * day, author: author, message: strings.Join(msgs, "\n\n"),
			apply: func(st *State) { st.NoStories = false }})
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].age > out[j].age })
	return out
}

var semver = regexp.MustCompile(`^(v?)(\d+)\.(\d+)\.(\d+)$`)

// back returns the version n patch releases earlier, borrowing from the
// minor version when the patch runs out. A version it cannot parse is
// returned unchanged.
func back(v string, n int) string {
	m := semver.FindStringSubmatch(v)
	if m == nil || n <= 0 {
		return v
	}
	major, _ := strconv.Atoi(m[2])
	minor, _ := strconv.Atoi(m[3])
	patch, _ := strconv.Atoi(m[4])
	patch -= n
	for patch < 0 {
		if minor == 0 {
			patch = 0
			break
		}
		minor--
		patch += 10
	}
	return fmt.Sprintf("%s%d.%d.%d", m[1], major, minor, patch)
}

func emptyDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s is not empty; export into a new or empty directory", dir)
	}
	return nil
}

func clearDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == ".git" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func writeFiles(dir string, files map[string][]byte) error {
	for _, p := range Paths(files) {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(p, ".sh") {
			mode = 0o755
		}
		if err := os.WriteFile(full, files[p], mode); err != nil {
			return err
		}
	}
	return nil
}

func git(dir string, env []string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return nil
}
