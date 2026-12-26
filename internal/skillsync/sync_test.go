package skillsync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCanonicalSkillDir(t *testing.T) {
	repoRoot := filepath.Join("testdata", "codex-imgen")
	want := filepath.Join(repoRoot, ".agents", "skills", "imgen")
	if got := CanonicalSkillDir(repoRoot); got != want {
		t.Fatalf("CanonicalSkillDir() = %q, want %q", got, want)
	}
}

func TestCheckReportsOnlyAgentsWhenOptionalRuntimesMissing(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)

	result, err := DefaultPaths(repoRoot, home).Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if len(result.Drift) != 1 {
		t.Fatalf("drift = %v", result.Drift)
	}
	if containsLine(result.Drift, "claude") {
		t.Fatalf("expected Claude to be skipped, got %v", result.Drift)
	}
	if containsLine(result.Drift, "openclaw") {
		t.Fatalf("expected OpenClaw to be skipped, got %v", result.Drift)
	}
	if !containsLine(result.Drift, "agents install missing") {
		t.Fatalf("expected missing Agents install, got %v", result.Drift)
	}
}

func TestCheckReportsMissingClaudeWhenClaudeDirectoryExists(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}

	result, err := DefaultPaths(repoRoot, home).Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if len(result.Drift) != 2 {
		t.Fatalf("drift = %v", result.Drift)
	}
	if !containsLine(result.Drift, "claude install missing") {
		t.Fatalf("expected missing Claude install, got %v", result.Drift)
	}
	if containsLine(result.Drift, "openclaw") {
		t.Fatalf("expected OpenClaw to be skipped, got %v", result.Drift)
	}
}

func TestCheckReportsMissingOpenClawWhenOpenClawDirectoryExists(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	if err := os.MkdirAll(filepath.Join(home, ".openclaw"), 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}

	result, err := DefaultPaths(repoRoot, home).Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if len(result.Drift) != 2 {
		t.Fatalf("drift = %v", result.Drift)
	}
	if !containsLine(result.Drift, "openclaw install missing") {
		t.Fatalf("expected missing OpenClaw install, got %v", result.Drift)
	}
	if containsLine(result.Drift, "claude") {
		t.Fatalf("expected Claude to be skipped, got %v", result.Drift)
	}
}

func TestApplyCopiesSourcesAndRemovesStaleFiles(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".openclaw"), 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	paths := DefaultPaths(repoRoot, home)
	writeFile(t, filepath.Join(paths.ClaudeInstallDir, "stale.md"), "old")
	writeFile(t, filepath.Join(paths.AgentsInstallDir, "stale.md"), "old")

	result, err := paths.Apply()
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if len(result.Applied) != 4 {
		t.Fatalf("applied = %v", result.Applied)
	}
	assertFile(t, filepath.Join(paths.ClaudeInstallDir, "SKILL.md"), "agents skill")
	assertFile(t, filepath.Join(paths.OpenClawInstallDir, "SKILL.md"), "agents skill")
	assertFile(t, filepath.Join(paths.AgentsInstallDir, "SKILL.md"), "agents skill")
	if _, err := os.Stat(filepath.Join(paths.ClaudeInstallDir, "stale.md")); !os.IsNotExist(err) {
		t.Fatalf("expected stale Claude install file to be removed, stat error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.AgentsInstallDir, "stale.md")); !os.IsNotExist(err) {
		t.Fatalf("expected stale Agents install file to be removed, stat error = %v", err)
	}

	check, err := paths.Check()
	if err != nil {
		t.Fatalf("Check returned error after Apply: %v", err)
	}
	if len(check.Drift) != 0 {
		t.Fatalf("drift after apply = %v", check.Drift)
	}
}

func TestApplySkipsOptionalRuntimesWhenDirectoriesMissing(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)

	result, err := paths.Apply()
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if len(result.Applied) != 2 {
		t.Fatalf("applied = %v", result.Applied)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("Claude directory stat error = %v, want not exist", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".openclaw")); !os.IsNotExist(err) {
		t.Fatalf("OpenClaw directory stat error = %v, want not exist", err)
	}
	assertFile(t, filepath.Join(paths.AgentsInstallDir, "SKILL.md"), "agents skill")
}

func TestApplySyncsRepositoryOpenClawFromAgentsSource(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	if err := os.MkdirAll(filepath.Join(home, ".openclaw"), 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	paths := DefaultPaths(repoRoot, home)
	writeFile(t, filepath.Join(repoRoot, ".openclaw", "skills", "imgen", "SKILL.md"), "stale openclaw skill")

	result, err := paths.Apply()
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if !containsLine(result.Applied, filepath.Join(repoRoot, ".openclaw", "skills", "imgen")) {
		t.Fatalf("expected repository openclaw skill to be applied, got %v", result.Applied)
	}
	assertFile(t, filepath.Join(repoRoot, ".openclaw", "skills", "imgen", "SKILL.md"), "agents skill")
	assertFile(t, filepath.Join(paths.OpenClawInstallDir, "SKILL.md"), "agents skill")
}

func TestCheckReportsChangedTargetFile(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)
	if _, err := paths.Apply(); err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	writeFile(t, filepath.Join(paths.AgentsInstallDir, "SKILL.md"), "changed")

	result, err := paths.Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if !containsLine(result.Drift, "agents file differs: SKILL.md") {
		t.Fatalf("expected changed file drift, got %v", result.Drift)
	}
}

func TestCompareSkillTreesReportsDifferences(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source")
	destination := filepath.Join(t.TempDir(), "destination")
	writeFile(t, filepath.Join(source, "SKILL.md"), "source skill")
	writeFile(t, filepath.Join(source, "references", "imgen-usage.md"), "usage")
	writeFile(t, filepath.Join(destination, "SKILL.md"), "changed skill")
	writeFile(t, filepath.Join(destination, "extra.md"), "extra")

	drift, err := CompareSkillTrees(source, destination, "openclaw skill")
	if err != nil {
		t.Fatalf("CompareSkillTrees returned error: %v", err)
	}
	if !containsLine(drift, "openclaw skill file differs: SKILL.md") {
		t.Fatalf("expected changed SKILL.md drift, got %v", drift)
	}
	if !containsLine(drift, "openclaw skill file missing: references/imgen-usage.md") {
		t.Fatalf("expected missing reference drift, got %v", drift)
	}
	if !containsLine(drift, "openclaw skill extra file: extra.md") {
		t.Fatalf("expected extra file drift, got %v", drift)
	}
}

func TestCheckReportsRepositorySkillMismatch(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)
	writeFile(t, filepath.Join(repoRoot, ".openclaw", "skills", "imgen", "SKILL.md"), "changed openclaw skill")

	result, err := paths.Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if !containsLine(result.Drift, "repo openclaw file differs: SKILL.md") {
		t.Fatalf("expected repo skill drift, got %v", result.Drift)
	}
}

func TestCheckReportsMissingRepositoryMirrorWithLegacyMessage(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)
	if err := os.RemoveAll(filepath.Join(repoRoot, ".openclaw", "skills", "imgen")); err != nil {
		t.Fatalf("RemoveAll returned error: %v", err)
	}

	result, err := paths.Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if !containsLine(result.Drift, "repo openclaw skill missing:") {
		t.Fatalf("expected legacy missing repo mirror drift, got %v", result.Drift)
	}
	if containsLine(result.Drift, "repo openclaw missing:") {
		t.Fatalf("expected missing repo mirror drift to keep legacy wording, got %v", result.Drift)
	}
}

func TestCheckReportsRepositoryReferenceMismatch(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)
	writeFile(t, filepath.Join(repoRoot, ".openclaw", "skills", "imgen", "references", "imgen-usage.md"), "changed usage")

	result, err := paths.Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if !containsLine(result.Drift, "repo openclaw file differs: references/imgen-usage.md") {
		t.Fatalf("expected repo reference drift, got %v", result.Drift)
	}
}

func TestCheckReportsMissingRepositoryReference(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)
	if err := os.Remove(filepath.Join(repoRoot, ".openclaw", "skills", "imgen", "references", "imgen-usage.md")); err != nil {
		t.Fatalf("Remove returned error: %v", err)
	}

	result, err := paths.Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if !containsLine(result.Drift, "repo openclaw file missing: references/imgen-usage.md") {
		t.Fatalf("expected missing repo reference drift, got %v", result.Drift)
	}
}

func TestCheckReportsExtraRepositoryReference(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)
	writeFile(t, filepath.Join(repoRoot, ".openclaw", "skills", "imgen", "references", "extra.md"), "extra")

	result, err := paths.Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if !containsLine(result.Drift, "repo openclaw extra file: references/extra.md") {
		t.Fatalf("expected extra repo reference drift, got %v", result.Drift)
	}
}

func TestCheckReportsMissingAndExtraInstallFiles(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)
	if _, err := paths.Apply(); err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if err := os.Remove(filepath.Join(paths.AgentsInstallDir, "references", "imgen-usage.md")); err != nil {
		t.Fatalf("Remove returned error: %v", err)
	}
	writeFile(t, filepath.Join(paths.AgentsInstallDir, "extra.md"), "extra")

	result, err := paths.Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if !containsLine(result.Drift, "agents file missing: references/imgen-usage.md") {
		t.Fatalf("expected missing file drift, got %v", result.Drift)
	}
	if !containsLine(result.Drift, "agents extra install file: extra.md") {
		t.Fatalf("expected extra file drift, got %v", result.Drift)
	}
}

func TestApplyRejectsDestinationOutsideExpectedSkillParent(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	outside := t.TempDir()
	paths := DefaultPaths(repoRoot, home)
	paths.ClaudeInstallDir = filepath.Join(outside, "skills", "imgen")
	writeFile(t, filepath.Join(paths.ClaudeInstallDir, "keep.md"), "keep")

	_, err := paths.Apply()
	if err == nil {
		t.Fatal("expected Apply to reject destination outside expected skill parent")
	}
	if !strings.Contains(err.Error(), "outside expected install parent") {
		t.Fatalf("error = %v", err)
	}
	assertFile(t, filepath.Join(paths.ClaudeInstallDir, "keep.md"), "keep")
}

func TestApplyRejectsAgentsDestinationOutsideExpectedSkillParent(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	outside := t.TempDir()
	paths := DefaultPaths(repoRoot, home)
	paths.AgentsInstallDir = filepath.Join(outside, "skills", "imgen")
	writeFile(t, filepath.Join(paths.AgentsInstallDir, "keep.md"), "keep")

	_, err := paths.Apply()
	if err == nil {
		t.Fatal("expected Apply to reject Agents destination outside expected skill parent")
	}
	if !strings.Contains(err.Error(), "outside expected install parent") {
		t.Fatalf("error = %v", err)
	}
	assertFile(t, filepath.Join(paths.AgentsInstallDir, "keep.md"), "keep")
}

func TestApplyRejectsRelativeDestination(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)
	paths.AgentsInstallDir = filepath.Join("relative", "skills", "imgen")

	_, err := paths.Apply()
	if err == nil {
		t.Fatal("expected Apply to reject relative destination")
	}
	if !strings.Contains(err.Error(), "destination must be absolute") {
		t.Fatalf("error = %v", err)
	}
}

func TestApplyAcceptsExplicitInstallDirOverride(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	claudeParent := filepath.Join(t.TempDir(), "custom-claude", "skills")
	openClawParent := filepath.Join(t.TempDir(), "custom-openclaw", "skills")
	agentsParent := filepath.Join(t.TempDir(), "custom-agents", "skills")
	paths := DefaultPaths(repoRoot, home).
		WithClaudeInstallDir(filepath.Join(claudeParent, "imgen")).
		WithOpenClawInstallDir(filepath.Join(openClawParent, "imgen")).
		WithAgentsInstallDir(filepath.Join(agentsParent, "imgen"))

	result, err := paths.Apply()
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if len(result.Applied) != 4 {
		t.Fatalf("applied = %v", result.Applied)
	}
	assertFile(t, filepath.Join(claudeParent, "imgen", "SKILL.md"), "agents skill")
	assertFile(t, filepath.Join(openClawParent, "imgen", "SKILL.md"), "agents skill")
	assertFile(t, filepath.Join(agentsParent, "imgen", "SKILL.md"), "agents skill")
}

func TestCheckReportsDestinationSymlinkAsDrift(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	paths := DefaultPaths(repoRoot, home)
	if _, err := paths.Apply(); err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if err := os.Remove(filepath.Join(paths.AgentsInstallDir, "SKILL.md")); err != nil {
		t.Fatalf("Remove returned error: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeFile(t, outside, "outside")
	if err := os.Symlink(outside, filepath.Join(paths.AgentsInstallDir, "SKILL.md")); err != nil {
		t.Fatalf("Symlink returned error: %v", err)
	}

	result, err := paths.Check()
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if !containsLine(result.Drift, "agents file is symlink: SKILL.md") {
		t.Fatalf("expected destination symlink drift, got %v", result.Drift)
	}
}

func TestApplyRejectsSourceSymlink(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	createSourceSkills(t, repoRoot)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	writeFile(t, outside, "secret")
	link := filepath.Join(repoRoot, ".agents", "skills", "imgen", "linked-secret.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("Symlink returned error: %v", err)
	}

	_, err := DefaultPaths(repoRoot, home).Apply()
	if err == nil {
		t.Fatal("expected Apply to reject source symlink")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("error = %v", err)
	}
}

func TestFindRepositoryRoot(t *testing.T) {
	repoRoot := t.TempDir()
	createSourceSkills(t, repoRoot)
	writeFile(t, filepath.Join(repoRoot, "go.mod"), "module example.test/imgen\n")
	nested := filepath.Join(repoRoot, "cmd", "skill-sync")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}

	found, err := FindRepositoryRoot(nested)
	if err != nil {
		t.Fatalf("FindRepositoryRoot returned error: %v", err)
	}
	if found != repoRoot {
		t.Fatalf("found = %q, want %q", found, repoRoot)
	}
}

func TestFindRepositoryRootFromReleaseLayout(t *testing.T) {
	for _, configName := range []string{"config.example.yaml", "config.yaml"} {
		t.Run(configName, func(t *testing.T) {
			repoRoot := t.TempDir()
			createSourceSkills(t, repoRoot)
			writeFile(t, filepath.Join(repoRoot, "configs", configName), "backend: {}\n")
			nested := filepath.Join(repoRoot, "configs")

			found, err := FindRepositoryRoot(nested)
			if err != nil {
				t.Fatalf("FindRepositoryRoot returned error: %v", err)
			}
			if found != repoRoot {
				t.Fatalf("found = %q, want %q", found, repoRoot)
			}
		})
	}
}

func TestFindRepositoryRootRejectsPersonalAgentsInstall(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".agents", "skills", "imgen", "SKILL.md"), "agents skill")
	nested := filepath.Join(home, "Projects", "example")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}

	if _, err := FindRepositoryRoot(nested); err == nil {
		t.Fatal("expected personal Agents install without a project marker to be rejected")
	}
}

func createSourceSkills(t *testing.T, repoRoot string) {
	t.Helper()
	writeFile(t, filepath.Join(repoRoot, ".agents", "skills", "imgen", "SKILL.md"), "agents skill")
	writeFile(t, filepath.Join(repoRoot, ".agents", "skills", "imgen", "references", "imgen-usage.md"), "usage")
	writeFile(t, filepath.Join(repoRoot, ".agents", "skills", "imgen", "evals", "evals.json"), "{}")
	writeFile(t, filepath.Join(repoRoot, ".openclaw", "skills", "imgen", "SKILL.md"), "agents skill")
	writeFile(t, filepath.Join(repoRoot, ".openclaw", "skills", "imgen", "references", "imgen-usage.md"), "usage")
	writeFile(t, filepath.Join(repoRoot, ".openclaw", "skills", "imgen", "evals", "evals.json"), "{}")
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
}

func assertFile(t *testing.T, path string, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile returned error: %v", err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, string(got), want)
	}
}

func containsLine(lines []string, want string) bool {
	for _, line := range lines {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}

func TestApplyRejectsOverlappingTreesBeforeChangingAnyTarget(t *testing.T) {
	for _, scenario := range []string{"same", "ancestor", "descendant", "parent symlink", "root symlink", "mirror alias", "nested targets", "duplicate targets", "symlink to source child", "case alias", "symlink traversal"} {
		t.Run(scenario, func(t *testing.T) {
			home := t.TempDir()
			root := filepath.Join(t.TempDir(), "skills", "imgen", "checkout")
			createSourceSkills(t, root)
			source := CanonicalSkillDir(root)
			paths := DefaultPaths(root, home)
			mirror := paths.openClawRepositoryDir()
			install := paths.AgentsInstallDir
			writeFile(t, filepath.Join(install, "keep.md"), "keep")
			writeFile(t, filepath.Join(mirror, "keep.md"), "keep")
			link := func(target, path string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			alias := filepath.Join(home, "custom", "skills")
			dst := filepath.Join(alias, "imgen")
			switch scenario {
			case "same":
				dst = source
			case "ancestor":
				dst = filepath.Dir(root)
			case "descendant":
				dst = filepath.Join(source, "new", "skills", "imgen")
			case "parent symlink":
				link(filepath.Dir(source), alias)
			case "root symlink":
				link(source, dst)
			case "mirror alias":
				if err := os.RemoveAll(filepath.Join(root, ".openclaw")); err != nil {
					t.Fatal(err)
				}
				link(filepath.Join(root, ".agents"), filepath.Join(root, ".openclaw"))
				writeFile(t, filepath.Join(mirror, "keep.md"), "keep")
			case "nested targets":
				dst = filepath.Join(install, "more", "skills", "imgen")
			case "duplicate targets":
				link(filepath.Dir(install), alias)
			case "symlink to source child":
				link(filepath.Join(source, "references"), alias)
			case "case alias":
				alt := filepath.Join(root, ".AGENTS", "skills", "imgen")
				if !dirExists(alt) {
					t.Skip("case-sensitive filesystem")
				}
				dst = filepath.Join(alt, "skills", "imgen")
			case "symlink traversal":
				base := filepath.Join(home, "link")
				link(filepath.Join(root, ".agents", "skills"), base)
				dst = base + string(filepath.Separator) + filepath.Join("..", "skills", "imgen")
			}
			paths = paths.WithClaudeInstallDir(dst)
			if _, err := paths.Apply(); err == nil {
				t.Error("overlap accepted")
			}
			assertFile(t, filepath.Join(source, "SKILL.md"), "agents skill")
			assertFile(t, filepath.Join(mirror, "keep.md"), "keep")
			assertFile(t, filepath.Join(install, "keep.md"), "keep")
		})
	}
}

func TestApplyRejectsCaseAliasesOnFirstInstall(t *testing.T) {
	testFirstInstallAliases(t, "custom", "CUSTOM")
}

func TestApplyRejectsUnicodeAliasesOnFirstInstall(t *testing.T) {
	t.Run("canonical", func(t *testing.T) { testFirstInstallAliases(t, "é", "e\u0301") })
	t.Run("case fold", func(t *testing.T) { testFirstInstallAliases(t, "Straße", "strasse") })
}

func testFirstInstallAliases(t *testing.T, original, alias string) {
	t.Helper()
	for _, scenario := range []string{"same", "nested", "reversed", "parent symlink"} {
		t.Run(scenario, func(t *testing.T) {
			root, home := t.TempDir(), t.TempDir()
			createSourceSkills(t, root)
			first := filepath.Join(home, original, "skills", "imgen")
			parent := home
			if scenario == "parent symlink" {
				parent = filepath.Join(t.TempDir(), "alias")
				if err := os.Symlink(home, parent); err != nil {
					t.Fatal(err)
				}
			}
			second := filepath.Join(parent, alias, "skills", "imgen")
			if scenario != "same" {
				second = filepath.Join(second, "nested", "skills", "imgen")
			}
			if scenario == "reversed" {
				first, second = second, first
			}
			paths := DefaultPaths(root, home).WithAgentsInstallDir(first).WithClaudeInstallDir(second)
			marker := filepath.Join(paths.openClawRepositoryDir(), "keep.md")
			writeFile(t, marker, "old mirror")
			if _, err := paths.Apply(); err != errTreeOverlap {
				t.Errorf("expected overlap rejection, got %v", err)
			}
			assertFile(t, marker, "old mirror")
			if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
				t.Errorf("expected untouched home, got %d entries, err = %v", len(entries), err)
			}
		})
	}
}

func TestApplyAllowsDistinctUnicodeInstallDirs(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	createSourceSkills(t, root)
	paths := DefaultPaths(root, home).
		WithAgentsInstallDir(filepath.Join(home, "é", "skills", "imgen")).
		WithClaudeInstallDir(filepath.Join(home, "e\u0300", "skills", "imgen"))
	if _, err := paths.Apply(); err != nil {
		t.Fatal(err)
	}
	if result, err := paths.Check(); err != nil || len(result.Drift) != 0 {
		t.Fatalf("unexpected install drift: %v, %v", result.Drift, err)
	}
}

func TestApplyRejectsLinkRoutesThroughRemovedTrees(t *testing.T) {
	for _, scenario := range []string{"source", "relative source", "mirror", "fresh install", "link before dotdot"} {
		t.Run(scenario, func(t *testing.T) {
			root, home, external := t.TempDir(), t.TempDir(), t.TempDir()
			paths := DefaultPaths(root, home)
			install := paths.AgentsInstallDir
			mirror := paths.openClawRepositoryDir()
			source := CanonicalSkillDir(root)
			writeFile(t, filepath.Join(install, "SKILL.md"), "old installation")
			bridge := filepath.Join(install, "bridge")
			link := func(target, path string) {
				t.Helper()
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			switch scenario {
			case "source":
				link(external, bridge)
				link(bridge, filepath.Join(root, ".agents"))
			case "relative source":
				rel, err := filepath.Rel(root, bridge)
				if err != nil {
					t.Fatal(err)
				}
				link(external, bridge)
				link(rel, filepath.Join(root, ".agents"))
			case "mirror":
				link(external, bridge)
				link(bridge, filepath.Join(root, ".openclaw"))
			case "fresh install":
				link(external, bridge)
				link(bridge, filepath.Join(home, "custom"))
				paths = paths.WithClaudeInstallDir(filepath.Join(home, "custom", "skills", "imgen"))
			case "link before dotdot":
				child := filepath.Join(external, "child")
				if err := os.Mkdir(child, 0755); err != nil {
					t.Fatal(err)
				}
				link(child, bridge)
				link(bridge+string(filepath.Separator)+"..", filepath.Join(root, ".agents"))
			}
			writeFile(t, filepath.Join(source, "SKILL.md"), "source")
			writeFile(t, filepath.Join(mirror, "SKILL.md"), "old mirror")
			if _, err := paths.Apply(); err == nil || !strings.Contains(err.Error(), "overlap") {
				t.Errorf("expected preflight overlap rejection, got %v", err)
			}
			assertFile(t, filepath.Join(install, "SKILL.md"), "old installation")
			assertFile(t, filepath.Join(mirror, "SKILL.md"), "old mirror")
			assertFile(t, filepath.Join(source, "SKILL.md"), "source")
		})
	}
}

func TestApplyAllowsSeparateSkillParentSymlink(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	createSourceSkills(t, root)
	target := t.TempDir()
	alias := filepath.Join(home, "skills")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	paths := DefaultPaths(root, home).WithAgentsInstallDir(filepath.Join(alias, "imgen"))
	if _, err := paths.Apply(); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(target, "imgen", "SKILL.md"), "agents skill")
}

func TestApplyAllowsSeparateMultiHopParentSymlink(t *testing.T) {
	root, home, target := t.TempDir(), t.TempDir(), t.TempDir()
	createSourceSkills(t, root)
	alias := filepath.Join(home, "skills")
	if err := os.Symlink(target, filepath.Join(home, "bridge")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("bridge", alias); err != nil {
		t.Fatal(err)
	}
	paths := DefaultPaths(root, home).WithAgentsInstallDir(filepath.Join(alias, "imgen"))
	if _, err := paths.Apply(); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(target, "imgen", "SKILL.md"), "agents skill")
}
