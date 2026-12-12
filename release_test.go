package lakeview

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// releaseRepo is a throwaway repo that holds scripts/release.sh, with a bare
// repo beside it as its origin. Its checks pass at once, and its `go` asks
// no module proxy, so a test can run a whole release and publish nothing.
type releaseRepo struct {
	t         *testing.T
	dir, bare string
	env       []string
}

func newReleaseRepo(t *testing.T, changelogHeading string) *releaseRepo {
	t.Helper()
	for _, tool := range []string{"git", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool, "is not available:", err)
		}
	}
	root := t.TempDir()
	r := &releaseRepo{t: t, dir: filepath.Join(root, "work"), bare: filepath.Join(root, "origin.git")}
	bin := filepath.Join(root, "bin")
	write := func(path, content string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "go"), "#!/bin/sh\necho \"go $*\"\n", 0o755)
	write(filepath.Join(r.dir, "scripts", "release.sh"), string(readFile(t, "scripts/release.sh")), 0o755)
	write(filepath.Join(r.dir, "scripts", "check.sh"), "echo checks passed\n", 0o755)
	write(filepath.Join(r.dir, "CHANGELOG.md"), "# Changelog\n\n"+changelogHeading+"\n\n- Everything.\n", 0o644)
	write(filepath.Join(r.dir, "client.go"), "package lakeview\n\nconst Version = \"0.1.0\"\n", 0o644)
	// The user's own git settings, such as signed tags or hooks, stay out. So
	// does every GIT_ variable: a pre-push hook run from a worktree sets
	// GIT_DIR, and with it each git call here would commit into the real
	// repository instead of the scratch one.
	var env []string
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "GIT_") {
			env = append(env, variable)
		}
	}
	r.env = append(env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.test", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.test")

	r.git("init", "-q", "--bare", r.bare)
	r.git("init", "-q", "-b", "main")
	r.git("add", ".")
	r.git("commit", "-q", "-m", "feat: everything")
	r.git("remote", "add", "origin", r.bare)
	r.git("push", "-q", "origin", "main")
	return r
}

func (r *releaseRepo) git(args ...string) string {
	r.t.Helper()
	command := exec.Command("git", args...)
	command.Dir, command.Env = r.dir, r.env
	output, err := command.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// release runs the script and returns what it printed and whether it passed.
func (r *releaseRepo) release(args ...string) (string, bool) {
	command := exec.Command("bash", append([]string{"scripts/release.sh"}, args...)...)
	command.Dir, command.Env = r.dir, r.env
	output, err := command.CombinedOutput()
	return string(output), err == nil
}

// tags returns the tags the checkout has and the tags its origin has.
func (r *releaseRepo) tags() (local, pushed string) {
	return r.git("tag", "--list"), r.git("ls-remote", "--tags", "origin")
}

func TestAReleaseDryRunChecksEverythingAndTagsNothing(t *testing.T) {
	r := newReleaseRepo(t, "## [0.1.0] - 2026-12-12")
	output, passed := r.release("-n", "0.1.0")
	if !passed || !strings.Contains(output, "checks passed") || !strings.Contains(output, "dry run passed") {
		t.Fatalf("the dry run must make the checks and pass:\n%s", output)
	}
	if local, pushed := r.tags(); local != "" || pushed != "" {
		t.Errorf("a dry run made the tags %q here and %q on the origin", local, pushed)
	}
	// What the dry run stopped before: the same release tags and pushes.
	output, passed = r.release("0.1.0")
	local, pushed := r.tags()
	if !passed || local != "v0.1.0" || !strings.Contains(pushed, "refs/tags/v0.1.0") {
		t.Fatalf("the release must push the tag: here %q, on the origin %q\n%s", local, pushed, output)
	}
	if !strings.Contains(pushed, r.git("rev-parse", "HEAD")) {
		t.Errorf("the pushed tag does not name HEAD: %s", pushed)
	}
}

func TestAReleaseRefusesWhatIsNotFinished(t *testing.T) {
	for name, heading := range map[string]string{"an undated entry": "## [0.1.0] - unreleased", "no date": "## [0.1.0]", "another version's entry": "## [0.1.1] - 2026-12-12"} {
		r := newReleaseRepo(t, heading)
		for _, args := range [][]string{{"0.1.0"}, {"-n", "0.1.0"}} {
			output, passed := r.release(args...)
			if passed || !strings.Contains(output, "CHANGELOG.md") || strings.Contains(output, "checks passed") {
				t.Errorf("%s, release %v: want a refusal that names CHANGELOG.md before the checks, got:\n%s", name, args, output)
			}
		}
		if local, pushed := r.tags(); local != "" || pushed != "" {
			t.Errorf("%s: the tags %q and %q were made", name, local, pushed)
		}
	}

	r := newReleaseRepo(t, "## [0.2.0] - 2026-12-12")
	output, passed := r.release("0.2.0")
	if local, _ := r.tags(); passed || !strings.Contains(output, "Version in client.go") || local != "" {
		t.Errorf("a version the code does not name must be refused, got:\n%s", output)
	}
}

func TestAReleaseWhosePushFailsLeavesNoTagBehind(t *testing.T) {
	r := newReleaseRepo(t, "## [0.1.0] - 2026-12-12")
	hook := filepath.Join(r.dir, ".git", "hooks", "pre-push")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho the gate said no\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	output, passed := r.release("0.1.0")
	local, pushed := r.tags()
	if passed || !strings.Contains(output, "the gate said no") || local != "" || pushed != "" {
		t.Fatalf("a refused push must fail the release and remove the tag: here %q, on the origin %q\n%s", local, pushed, output)
	}
	// With the tag gone, the next run is not stopped by "already exists".
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if output, passed := r.release("0.1.0"); !passed {
		t.Errorf("the release after the fix must pass:\n%s", output)
	}
}
