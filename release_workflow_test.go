package outage_test

// This file guards the release workflow's archive provenance and Homebrew integration.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func releaseWorkflow(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func TestHomebrewReleaseWorkflowContract(t *testing.T) {
	workflow := releaseWorkflow(t)
	job := regexp.MustCompile(`(?ms)^  homebrew:\n(.*?)(?:^  [a-z][a-z_-]*:\n|\z)`).FindStringSubmatch(workflow)
	if job == nil {
		t.Fatal("release workflow must call the common Homebrew workflow")
	}
	for _, required := range []string{
		"    if: github.event_name == 'push' && needs.publish.outputs.homebrew-eligible == 'true'\n",
		"    needs: publish\n",
		"    permissions:\n      contents: read\n",
		"      formula: outage\n",
		"      tag: ${{ github.ref_name }}\n",
		"      app-id: ${{ vars.HOMEBREW_TAP_APP_ID }}\n",
		"    secrets:\n      app-private-key: ${{ secrets.HOMEBREW_TAP_APP_PRIVATE_KEY }}\n",
	} {
		if !strings.Contains(job[1], required) {
			t.Errorf("Homebrew caller missing contract: %q", required)
		}
	}
	pin := regexp.MustCompile(`(?m)^    uses: zaubermaerchen/homebrew-tap/\.github/workflows/update-formula\.yml@([a-f0-9]{40})$`).FindStringSubmatch(job[1])
	if pin == nil {
		t.Fatal("Homebrew caller must pin the tap's common workflow")
	}
	if !strings.Contains(job[1], "      automation-ref: "+pin[1]+"\n") {
		t.Error("common workflow and automation checkout must use the same revision")
	}
	for _, forbidden := range []string{"always()", "contents: write", "pull-requests: write", "    steps:", "    runs-on:", "secrets: inherit"} {
		if strings.Contains(job[1], forbidden) {
			t.Errorf("Homebrew caller must not include %q", forbidden)
		}
	}
}

func TestReleasePublishHomebrewEligibility(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("release workflow runs Bash on Ubuntu")
	}
	workflow := releaseWorkflow(t)
	if !strings.Contains(workflow, "      homebrew-eligible: ${{ steps.homebrew-eligibility.outputs.homebrew-eligible }}\n") {
		t.Error("publish must expose Homebrew eligibility to its dependent job")
	}
	script := regexp.MustCompile(`(?ms)^      - name: Classify Homebrew release\n        id: homebrew-eligibility\n        shell: bash\n        env:\n          VERSION: \$\{\{ github.ref_name \}\}\n        run: \|\n(.*?)(?:\n  homebrew:|\z)`).FindStringSubmatch(workflow)
	if script == nil {
		t.Fatal("Homebrew eligibility step not found")
	}
	for _, tc := range []struct{ tag, eligible string }{
		{"v1.2.3", "true"},
		{"v0.0.0", "true"},
		{"v1.2.3-alpha", "false"},
		{"v1.2.3+build", "false"},
		{"v01.2.3", "false"},
		{"v1.02.3", "false"},
		{"v1.2.03", "false"},
		{"v1.2", "false"},
		{"v1.2.3.4", "false"},
		{"v1.2.x", "false"},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			outputPath := filepath.Join(t.TempDir(), "output")
			command := exec.Command("bash", "-c", script[1])
			command.Env = append(os.Environ(), "VERSION="+tc.tag, "GITHUB_OUTPUT="+outputPath)
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("eligibility script failed: %v\n%s", err, output)
			}
			output, err := os.ReadFile(outputPath)
			if err != nil {
				t.Fatal(err)
			}
			want := "homebrew-eligible=" + tc.eligible + "\n"
			if string(output) != want {
				t.Fatalf("eligibility output = %q, want %q", output, want)
			}
		})
	}
}

func TestReleaseProvenanceWorkflow(t *testing.T) {
	workflow := releaseWorkflow(t)
	publish := regexp.MustCompile(`(?ms)^  publish:\n(.*?)^  homebrew:\n`).FindStringSubmatch(workflow)
	if publish == nil {
		t.Fatal("publish job not found")
	}
	for _, permission := range []string{"id-token: write", "attestations: write"} {
		if !strings.Contains(publish[1], "      "+permission+"\n") || strings.Count(workflow, permission) != 1 {
			t.Errorf("expected only publish to have %s", permission)
		}
	}
	steps := []string{
		"- name: Generate and verify checksums",
		"- name: Check tag and release availability",
		"uses: actions/attest@",
		"subject-checksums: dist/SHA256SUMS",
		"- name: Create GitHub release",
	}
	remaining := publish[1]
	for _, step := range steps {
		_, rest, ok := strings.Cut(remaining, step)
		if !ok {
			t.Fatalf("publish job missing %q in expected order", step)
		}
		remaining = rest
	}
}

func releaseStepScript(t *testing.T, step string) string {
	t.Helper()
	pattern := `(?m)^      - name: ` + regexp.QuoteMeta(step) + `\n(?:        [^\n]*\n)*?        run: \|\n((?:          [^\n]*\n|\n)+)`
	match := regexp.MustCompile(pattern).FindStringSubmatch(releaseWorkflow(t))
	if match == nil {
		t.Fatalf("shell step %q not found", step)
	}
	return match[1]
}

func TestReleaseArchiveChecksums(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("release workflow uses Ubuntu tools")
	}
	script := releaseStepScript(t, "Generate and verify checksums")
	archives := []string{
		"outage-v1.2.3-darwin-amd64.tar.gz",
		"outage-v1.2.3-darwin-arm64.tar.gz",
		"outage-v1.2.3-linux-amd64.tar.gz",
		"outage-v1.2.3-linux-arm64.tar.gz",
		"outage-v1.2.3-linux-armv6.tar.gz",
		"outage-v1.2.3-windows-amd64.zip",
		"outage-v1.2.3-windows-arm64.zip",
	}
	for _, tc := range []struct {
		name   string
		files  []string
		wantOK bool
	}{
		{"expected", archives, true},
		{"missing", archives[1:], false},
		{"unexpected", append([]string{"unexpected.zip"}, archives...), false},
		{"substituted", append([]string{"unexpected.zip"}, archives[1:]...), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dist := filepath.Join(root, "dist")
			if err := os.Mkdir(dist, 0755); err != nil {
				t.Fatal(err)
			}
			for _, name := range tc.files {
				if err := os.WriteFile(filepath.Join(dist, name), []byte(name), 0644); err != nil {
					t.Fatal(err)
				}
			}
			command := exec.Command("bash", "-c", script)
			command.Dir = root
			command.Env = append(os.Environ(), "VERSION=v1.2.3")
			if out, err := command.CombinedOutput(); (err == nil) != tc.wantOK {
				t.Fatalf("checksum step: %v\n%s", err, out)
			}
			if !tc.wantOK {
				return
			}
			manifest, err := os.ReadFile(filepath.Join(dist, "SHA256SUMS"))
			if err != nil {
				t.Fatal(err)
			}
			var want strings.Builder
			for _, archive := range archives {
				fmt.Fprintf(&want, "%x  %s\n", sha256.Sum256([]byte(archive)), archive)
			}
			if string(manifest) != want.String() {
				t.Errorf("SHA256SUMS = %q, want %q", manifest, want.String())
			}
		})
	}
}

func TestReleaseTagPreflight(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("release workflow runs Bash on Ubuntu")
	}
	script := releaseStepScript(t, "Check tag and release availability")
	bin := t.TempDir()
	mockGH := `#!/bin/sh
case "$*" in
  'api repos/example/outage/commits/refs/tags/v1.2.3 --jq .sha')
    [ "$RESULT" != "tag query failed" ] || exit 1
    printf '%s\n' "$TAG_COMMIT"
    ;;
  "api --paginate repos/example/outage/releases?per_page=100 --jq .[].tag_name")
    [ "$RESULT" != "releases query failed" ] || exit 1
    printf '%s\n' v1.2.30
    if [ "$RESULT" = "existing release" ]; then
      printf '%s\n' v1.2.3
    fi
    ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(mockGH), 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		tagCommit string
		wantOK    bool
	}{
		{"available", "abc", true},
		{"tag moved", "def", false},
		{"tag query failed", "abc", false},
		{"existing release", "abc", false},
		{"releases query failed", "abc", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := exec.Command("bash", "-c", script)
			command.Env = append(os.Environ(),
				"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"GH_REPO=example/outage", "VERSION=v1.2.3", "GITHUB_SHA=abc",
				"RESULT="+tc.name, "TAG_COMMIT="+tc.tagCommit,
			)
			if out, err := command.CombinedOutput(); (err == nil) != tc.wantOK {
				t.Fatalf("preflight step: %v\n%s", err, out)
			}
		})
	}
}
