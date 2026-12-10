package buildpins_test

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type mutation struct{ name, file, old, new, want string }

func mutations(t *testing.T, cases ...mutation) {
	t.Helper()
	baseline := live(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := maps.Clone(baseline)
			if tc.old == "" {
				src[tc.file] += tc.new
			} else {
				if !strings.Contains(src[tc.file], tc.old) {
					t.Fatalf("fixture anchor missing in %s: %q", tc.file, tc.old)
				}
				src[tc.file] = strings.Replace(src[tc.file], tc.old, tc.new, 1)
			}
			err := check(src)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertDiagnostic(t, err, tc.file, tc.want)
		})
	}
}

func assertDiagnostic(t *testing.T, err error, file, want string) {
	t.Helper()
	prefix := regexp.MustCompile(`^` + regexp.QuoteMeta(file) + `:[1-9][0-9]*: `)
	if err == nil || !prefix.MatchString(err.Error()) || !strings.Contains(err.Error(), want) {
		t.Fatalf("wanted %s:<line>: …%s…, got %v", file, want, err)
	}
}

const (
	pgRef       = `postgres:17.10-alpine@sha256:742f40ea20b9ff2ff31db5458d127452988a2164df9e17441e191f3b72252193`
	smtpRef     = `rnwood/smtp4dev:3.16.0@sha256:958d388c9bdf48af91db0c3356498844ab6c21b5c5dc7cfe9def6803ad2ca051`
	goRef       = `golang:1.27.5-alpine@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d`
	runtimeRef  = `gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5`
	appBuild    = "    build:\n      context: .\n      dockerfile: Dockerfile.dev\n"
	setupInputs = "          go-version-file: go.mod\n"
)

func TestImagePins(t *testing.T) {
	mutations(t,
		mutation{"no-builder", prod, "FROM " + goRef + " AS builder", "# removed", "missing mapped Go FROM"},
		mutation{"no-dev-base", dev, "FROM " + goRef, "# removed", "missing mapped Go FROM"},
		mutation{"no-runtime", prod, "FROM " + runtimeRef, "# removed", "missing mapped Distroless FROM"},
		mutation{"no-compose-postgres", compose, "    image: " + pgRef, "    # removed", "missing image"},
		mutation{"no-compose-smtp", compose, "    image: " + smtpRef, "    # removed", "missing image"},
		mutation{"no-ci-postgres", ci, "        image: " + pgRef, "        # removed", "missing image"},
		mutation{"no-app-image", compose, "    image: light-party-dev", "    # removed", "missing image"},
		mutation{"local-app", compose, "    image: light-party-dev", "    image: 'light-party-dev'", ""},
		mutation{"no-own-build", compose, appBuild, "", "service app image requires"},
		mutation{"another-build-does-not-exempt", compose, "  smtp4dev:", "  other:\n    build: .\n    image: local-only\n  extra:\n    image: alpine\n  smtp4dev:", "service extra image requires"},
		mutation{"external-build-decoy", compose, "  postgres:", "  postgres:\n    build: .", "mapped external service postgres cannot have a build exemption"},
		mutation{"runtime-latest", prod, runtimeRef, "gcr.io/distroless/static:latest", "FROM requires"},
		mutation{"new-stage", prod, "", "\nFrOm --platform=$BUILDPLATFORM \\\n  alpine AS extra\n", "FROM requires"},
		mutation{"series-tag", dev, goRef, strings.Replace(goRef, "1.27.5", "1.27", 1), "FROM requires"},
		mutation{"no-digest", compose, smtpRef, strings.Split(smtpRef, "@")[0], "pinned external image"},
		mutation{"bad-digest", ci, pgRef, pgRef + "g", "service postgres image requires"},
		mutation{"new-service", ci, "    services:\n", "    services:\n      cache:\n        image: 'redis:latest'\n", "service cache image requires"},
		mutation{"string-container", ci, "  docker:\n", "  docker:\n    container: 'alpine:latest'\n", "job container image requires"},
		mutation{"mapping-container", ci, "  docker:\n", "  docker:\n    'container':\n      'image': alpine:3.22\n", "job container image requires"},
		mutation{"pinned-container", ci, "  docker:\n", "  docker:\n    container:\n      image: '" + pgRef + "'\n", ""},
	)
}

func TestRunnerPins(t *testing.T) {
	const end = "\n  new_job:\n    steps:\n      - run: echo hi\n    runs-on: "
	cases := []mutation{
		{"new-latest", ci, "", end + "ubuntu-latest\n", "new_job has floating or unresolved runs-on"},
		{"quoted", ci, "", end + "'ubuntu-latest'\n", "new_job has floating or unresolved runs-on"},
		{"flow-list", ci, "", end + "[self-hosted, 'windows-latest']\n", "new_job has floating or unresolved runs-on"},
		{"block-list", ci, "", end + "\n    - self-hosted\n    - macos-latest\n", "new_job has floating or unresolved runs-on"},
		{"expression", ci, "", end + "${{ matrix.os }}\n", "new_job has floating or unresolved runs-on"},
		{"valid-list", ci, "", end + "[self-hosted, x64]\n", ""},
	}
	for _, job := range []string{"lint", "test", "docker"} {
		old := "  " + job + ":\n    runs-on: ubuntu-24.04\n"
		cases = append(cases, mutation{job + "-missing", ci, old, "  " + job + ":\n", job + " missing runs-on"}, mutation{job + "-changed", ci, old, "  " + job + ":\n    runs-on: windows-2025\n", job + " requires a fixed Ubuntu"})
	}
	mutations(t, cases...)
}

func TestGoPins(t *testing.T) {
	mutations(t,
		mutation{"absent", gomod, "toolchain go1.27.5", "// toolchain go1.27.5", "missing toolchain"},
		mutation{"series", gomod, "toolchain go1.27.5", "toolchain go1.27", "one exact Go patch"},
		mutation{"baseline", gomod, "go 1.27\n", "go 1.27.6\n", "baseline exceeds toolchain"},
		mutation{"prod-patch", prod, goRef, strings.Replace(goRef, "1.27.5", "1.27.4", 1), "Go FROM must match"},
		mutation{"dev-patch", dev, goRef, strings.Replace(goRef, "1.27.5", "1.27.4", 1), "Go FROM must match"},
		mutation{"lint-version", ci, setupInputs, setupInputs + "          'go-version': '1.27.4'\n", "setup-go must select Go solely"},
		mutation{"test-file", ci, setupInputs + "      - name: Install migrate\n", "          go-version-file: another.mod\n      - name: Install migrate\n", "setup-go must select Go solely"},
		mutation{"test-missing-file", ci, setupInputs + "      - name: Install migrate\n", "          cache: false\n      - name: Install migrate\n", "setup-go must select Go solely"},
		mutation{"override", ci, "  test:\n", "  test:\n    # next job step may not change the selected toolchain\n", ""},
		mutation{"env-override", ci, "    env:\n      TEST_DATABASE_URL:", "    env:\n      GOTOOLCHAIN: auto\n      TEST_DATABASE_URL:", "GOTOOLCHAIN must be local"},
	)
}

func TestPostgresAgreement(t *testing.T) {
	mutations(t,
		mutation{"tag", ci, pgRef, strings.Replace(pgRef, "17.10", "17.9", 1), "Postgres image differs"},
		mutation{"digest", ci, pgRef, pgRef[:len(pgRef)-1] + "a", "Postgres image differs"},
	)
}

const (
	fixtureURL   = "https://example.org/project/releases/download/v1.2.3/archive"
	fixtureHash  = "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
	verifiedCurl = "curl -fsSL -o archive " + fixtureURL + " && echo '" + fixtureHash + "  archive' | sha256sum -c"
)

func TestMakeDownloads(t *testing.T) {
	mutations(t,
		mutation{"latest", makefile, "", "\nnew-target:\n\tcurl -fsSL https://example.org/releases/latest/download/file -o file\n", "download requires"},
		mutation{"no-version", makefile, "", "\nnew-target:\n\t" + strings.Replace(verifiedCurl, fixtureURL, "https://example.org/archive", 1) + "\n", "download requires"},
		mutation{"version-in-asset-not-tag", makefile, "", "\nnew-target: ; " + strings.Replace(verifiedCurl, fixtureURL, "https://example.org/releases/download/main/archive-1.2.3.zip", 1) + "\n", "download requires"},
		mutation{"no-check", makefile, "", "\nnew-target:\n\twget -O archive " + fixtureURL + "\n", "download requires"},
		mutation{"valid", makefile, "", "\nnew-target: ; @" + verifiedCurl + "\n", ""},
		mutation{"inline-var", makefile, "", "\nFETCH := c\"ur\"l\nnew-target: ; @$(FETCH) \\\n  -fsSL " + fixtureURL + " -o archive\n", "download requires"},
		mutation{"wrong-file", makefile, "", "\nnew-target: ; " + strings.Replace(verifiedCurl, "  archive", "  other", 1) + "\n", "download requires"},
		mutation{"ignored-check", makefile, "", "\nnew-target: ; -" + verifiedCurl + "\n", "download requires"},
		mutation{"primary-bundle-url", makefile, "/$(DAISYUI_VERSION)/daisyui.mjs", "/v5.8.3/daisyui.mjs", "daisyui-install must download both"},
		mutation{"theme-bundle-url", makefile, "/$(DAISYUI_VERSION)/daisyui-theme.mjs", "/$(DAISYUI_VERSION)/daisyui.mjs", "daisyui-install must download both"},
		mutation{"missing-bundle", makefile, "-o \"$$stage/daisyui-theme.mjs\"", "-o \"$$stage/daisyui.mjs\"", "daisyui-install must download both"},
		mutation{"swapped-checksum", makefile, "'$(DAISYUI_SHA256)' daisyui.mjs", "'$(DAISYUI_THEME_SHA256)' daisyui.mjs", "invalid DAISYUI_CHECKSUMS"},
		mutation{"http-status", makefile, "curl -fsSL --connect-timeout", "curl -sSL --connect-timeout", "daisyui-install must download both"},
		mutation{"unrelated-check", makefile, "$(DAISYUI_CHECKSUMS) | sha256sum -c --strict);", "echo unrelated | sha256sum -c --strict);", "daisyui-install must download both"},
		mutation{"ignored", makefile, "sha256sum -c --strict);", "sha256sum -c --strict || true);", "daisyui-install must download both"},
		mutation{"unreachable", makefile, "(cd \"$$stage\" &&", "(true || cd \"$$stage\" &&", "daisyui-install must download both"},
		mutation{"missing-owner", makefile, "DAISYUI_VERSION      := v5.8.3", "# removed", "missing DAISYUI_VERSION"},
	)
}

func TestImageBuildTargetsVerifyDaisy(t *testing.T) {
	const ensure = "(cd web/static/css && $(DAISYUI_CHECKSUMS) | sha256sum -c --strict) >/dev/null 2>&1 || $(MAKE) daisyui-install"
	mutations(t,
		mutation{"prod-unverified", makefile, "prod: daisyui-ensure\n", "prod:\n", "target prod builds an image without the daisyui-ensure"},
		mutation{"docker-build-unverified", makefile, "docker-build: daisyui-ensure\n", "docker-build:\n", "target docker-build builds an image without"},
		mutation{"other-prereq", makefile, "prod: daisyui-ensure\n", "prod: build\n", "target prod builds an image"},
		mutation{"commented-prereq", makefile, "prod: daisyui-ensure\n", "prod: # daisyui-ensure\n", "target prod builds an image"},
		mutation{"new-target", makefile, "", "\nimage:\n\tdocker build -t x .\n", "target image builds an image"},
		mutation{"inline-recipe", makefile, "", "\nimage: ; @docker build .\n", "target image builds an image"},
		mutation{"make-var-alias", makefile, "", "\nDOCKER := docker\nimage:\n\t$(DOCKER) build .\n", "target image builds an image"},
		mutation{"shell-alias", makefile, "", "\nimage:\n\tD=docker; $$D build .\n", "target image builds an image"},
		mutation{"quoted-cli", makefile, "", "\nimage:\n\t\"docker\" buildx build .\n", "target image builds an image"},
		mutation{"podman", makefile, "", "\nimage:\n\tpodman build .\n", "target image builds an image"},
		mutation{"compose-build", makefile, "", "\nimage:\n\tdocker compose -f compose.dev.yaml up --build\n", "target image builds an image"},
		mutation{"unverified-intermediate", makefile, "", "\nprep: build\nimage: prep\n\tdocker build .\n", "target image builds an image"},
		mutation{"transitive", makefile, "", "\nprep: daisyui-ensure\nimage: prep\n\tdocker build .\n", ""},
		mutation{"separate-rule-line", makefile, "", "\nimage: daisyui-ensure\nimage:\n\tdocker build .\n", ""},
		mutation{"prereq-var", makefile, "", "\nVERIFY := daisyui-ensure\nimage: $(VERIFY)\n\tdocker build .\n", ""},
		mutation{"ensure-ignores-mismatch", makefile, ensure, "true", "daisyui-ensure must verify both bundles"},
		mutation{"ensure-no-reinstall", makefile, "|| $(MAKE) daisyui-install", "|| true", "daisyui-ensure must verify both bundles"},
		mutation{"ensure-missing", makefile, "daisyui-ensure:\n", "daisyui-ensure-old:\n", "daisyui-ensure must verify both bundles"},
	)
}

func TestRunPins(t *testing.T) {
	cases := []mutation{
		{"new-docker-fetch", prod, "", "\nRUN curl -fsSL https://example.org/releases/latest/download/archive -o archive\n", "download requires"},
		{"new-docker-install", prod, "", "\nRUN go \\\n  install example.org/tool@latest\n", "requires an exact"},
		{"new-workflow-install", ci, "", "      - run: go install example.org/tool@latest\n", "requires an exact"},
		{"shell-fetch-alias", prod, "", "\nRUN FETCH=/usr/bin/wget; $FETCH -O archive https://example.org/archive\n", "download requires"},
		{"shell-install-alias", ci, "", "      - run: |\n          GO=go\n          $GO install example.org/tool@latest\n", "requires a supported command"},
		{"split-command-name", prod, "", "\nRUN cu\\\nrl -o archive https://example.org/archive\n", "download requires"},
		{"new-workflow-fetch", ci, "", "      - run: curl -fsSL " + fixtureURL + " -o archive\n", "download requires"},
		{"new-workflow-verified", ci, "", "      - run: |\n          " + verifiedCurl + "\n", ""},
		{"no-errexit-override", ci, "", "      - shell: bash {0}\n        run: " + verifiedCurl + "\n", "unsupported shell"},
		{"allow-local-install", prod, "", "\nRUN go install ./...\n", ""},
		{"new-workflow-wrong-file", ci, "", "      - run: " + strings.Replace(verifiedCurl, "  archive", "  different", 1) + "\n", "download requires"},
	}
	for _, m := range []struct{ file, module, version string }{{ci, migrate, "v4.20.1"}, {ci, sqlc, "v1.31.1"}, {dev, air, "v1.67.5"}, {dev, migrate, "v4.20.1"}} {
		install := "go install "
		if m.module == migrate {
			install += "-tags postgres "
		}
		pin := m.module + "@" + m.version
		cases = append(cases, mutation{m.file + "/unpin/" + m.module, m.file, pin, m.module + "@latest", "requires an exact"}, mutation{m.file + "/drop/" + m.module, m.file, install + pin, "true", "missing go install " + m.module})
	}
	for _, file := range []string{prod, dev} {
		for _, arch := range []string{"arm64-musl", "x64-musl"} {
			prefix := `TW_ARCH="` + arch + `";`
			cases = append(cases, mutation{file + "/" + arch, file, prefix + ` \`, prefix + ` TW_HASH="wrong-file"; \`, "download requires"})
		}
	}
	mutations(t, cases...)
}

func TestInputDiagnostics(t *testing.T) {
	mutations(t,
		mutation{"duplicate", ci, "    runs-on: ubuntu-24.04", "    'runs-on': ubuntu-24.04\n    runs-on: windows-latest", "duplicate YAML key runs-on"},
		mutation{"alias", ci, "    runs-on: ubuntu-24.04", "    runs-on: *other", "unsupported YAML alias"},
		mutation{"unsupported-jobs", ci, "jobs:\n", "jobs: {task: {runs-on: ubuntu-latest}}\n", "unsupported YAML alias, tag or flow mapping"},
		mutation{"decoy-workflow", ci, "    runs-on: ubuntu-24.04", "    # runs-on: ubuntu-24.04", "lint missing runs-on"},
		mutation{"decoy-docker", prod, "FROM " + runtimeRef, "# FROM " + runtimeRef, "missing mapped Distroless FROM"},
		mutation{"duplicate-owner", gomod, "", "\ntoolchain go1.27.5\n", "one exact Go patch"},
		mutation{"unsupported-run", dev, "", "\nRUN [\"curl\", \"https://example.org/latest\"]\n", "unsupported Docker RUN"},
	)
	for _, extension := range []string{"yaml", "yml"} {
		t.Run(extension, func(t *testing.T) {
			root := t.TempDir()
			for name, text := range live(t) {
				put(t, root, name, text)
			}
			file := filepath.ToSlash(filepath.Join(filepath.Dir(ci), "additional."+extension))
			put(t, root, file, "jobs:\n  extra:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo hi\n")
			src, err := load(root)
			if err != nil {
				t.Fatal(err)
			}
			assertDiagnostic(t, check(src), file, "extra has floating or unresolved runs-on")
			if err := os.Remove(filepath.Join(root, gomod)); err != nil {
				t.Fatal(err)
			}
			_, err = load(root)
			if err == nil || !strings.HasPrefix(err.Error(), gomod+":") || !os.IsNotExist(unwrapReadError(err)) {
				t.Fatalf("want missing %s diagnostic, got %v", gomod, err)
			}
			if err := os.Mkdir(filepath.Join(root, gomod), 0700); err != nil {
				t.Fatal(err)
			}
			_, err = load(root)
			if err == nil || !strings.HasPrefix(err.Error(), gomod+":") || !strings.Contains(err.Error(), "directory") {
				t.Fatalf("want unreadable %s diagnostic, got %v", gomod, err)
			}
		})
	}
}

func unwrapReadError(err error) error {
	if w, ok := err.(interface{ Unwrap() error }); ok {
		return w.Unwrap()
	}
	return err
}

func put(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLintPin(t *testing.T) {
	mutations(t,
		mutation{"floating", ci, "version: v2.15.0", "version: latest", "golangci-lint version must be an exact release"},
		mutation{"missing", ci, "version: v2.15.0", "args: --verbose", "golangci-lint version must be an exact release"},
		mutation{"updated", ci, "version: v2.15.0", "'version': 'v2.16.0'", ""},
	)
}
