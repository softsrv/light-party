package buildpins_test

import (
	"net/url"
	"regexp"
	"strings"
)

// Downloads are admitted by a small allowlist of auditable command shapes,
// not by finding a checksum somewhere after a fetch. General shell control
// flow is not modeled: use a supported fail-fast chain or extend the guard.
var (
	hash               = regexp.MustCompile(`^[a-f0-9]{64}$`)
	fetchWord          = regexp.MustCompile(`(?:^|[\s;|&('"/])(?:curl|wget)(?:$|[\s;|&)'"\\])`)
	archiveVersion     = regexp.MustCompile(`(?:^|[/_.-])v?[0-9]+\.[0-9]+\.[0-9]+(?:[/_.-]|$)`)
	simpleDownload     = regexp.MustCompile(`^(?:curl -fsSL (?:-o ([A-Za-z0-9_./-]+) (\S+)|(\S+) -o ([A-Za-z0-9_./-]+))|wget -O ([A-Za-z0-9_./-]+) (\S+)) && (?:echo|printf '%s\\n') ['"]([a-f0-9]{64}) +([A-Za-z0-9_./-]+)['"] \| sha256sum -c(?: --strict)?$`)
	tailwind           = regexp.MustCompile(`^(?:apk add --no-cache curl libstdc\+\+ && )?ARCH=\$\(uname -m\) && if \[ "\$ARCH" = "aarch64" \]; then TW_ARCH="arm64-musl"; TW_HASH="([a-f0-9]{64})"; else TW_ARCH="x64-musl"; TW_HASH="([a-f0-9]{64})"; fi && curl -fsSL "https://github\.com/tailwindlabs/tailwindcss/releases/download/(v[0-9]+\.[0-9]+\.[0-9]+)/tailwindcss-linux-\$\{TW_ARCH\}" -o /usr/local/bin/tailwindcss && echo "\$\{TW_HASH\} /usr/local/bin/tailwindcss" \| sha256sum -c && chmod \+x /usr/local/bin/tailwindcss$`)
	makeAssign         = regexp.MustCompile(`^(?:(?:override|export|private)\s+)*([A-Za-z0-9_.-]+)\s*[:?+!]*=\s*(.*)$`)
	makeVar            = regexp.MustCompile(`\$\(([A-Za-z0-9_.-]+)\)|\$\{([A-Za-z0-9_.-]+)\}`)
	makeFetchDirective = regexp.MustCompile(`^(?:(?:override|export|private)\s+)*(?:\.IGNORE|\.RECIPEPREFIX|\.ONESHELL|\.SHELLFLAGS|SHELL)\s*[:+?!=]`)
	apkInstall         = regexp.MustCompile(`(?:^|[;&]\s*)apk add [A-Za-z0-9_ .+-]+(?:$| &&)`)
	shellAssignment    = regexp.MustCompile(`(?:^|[;\n]|&&)\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)=([A-Za-z0-9_./'-]+|"[A-Za-z0-9_./-]+")`)
	shellVariable      = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)
	shellUnquote       = strings.NewReplacer(`"`, "", `'`, "", `\`, "")
	installWords       = regexp.MustCompile(`(?:^|[\s;|&('"/])go[\s'"\\]+install(?:$|[\s;|&)'"\\])`)
	containerCLI       = regexp.MustCompile(`(?:^|[\s;|&('"/])(?:docker|podman|nerdctl|buildah)(?:$|[\s;|&)'"\\])`)
	buildWord          = regexp.MustCompile(`(?:^|[\s;|&('"])(?:build|bud|--build)(?:$|[\s;|&)'"=\\])`)
	simpleInstall      = regexp.MustCompile(`^go install (?:-tags [A-Za-z0-9_,]+ )?([A-Za-z0-9_./@-]+(?: [A-Za-z0-9_./@-]+)*)$`)
)

const (
	daisyStart  = `set -eu; stage=$$(mktemp -d web/static/css/.daisyui.XXXXXXXX); trap 'rm -rf "$$stage"' EXIT; trap 'exit 1' HUP INT TERM; `
	daisyCurl   = `curl -fsSL --connect-timeout 10 --max-time 120 -o "$$stage/`
	daisyURL    = `"https://github.com/saadeghi/daisyui/releases/download/$(DAISYUI_VERSION)/`
	daisyFinish = `(cd "$$stage" && $(DAISYUI_CHECKSUMS) | sha256sum -c --strict); mv -f "$$stage/daisyui.mjs" "$$stage/daisyui-theme.mjs" web/static/css/; echo "Verified DaisyUI $(DAISYUI_VERSION) bundles installed in web/static/css/"`
	daisyEnsure = "@command -v sha256sum >/dev/null || { echo 'DaisyUI requires sha256sum (GNU coreutils).' >&2; exit 1; }\n" +
		"@(cd web/static/css && $(DAISYUI_CHECKSUMS) | sha256sum -c --strict) >/dev/null 2>&1 || $(MAKE) daisyui-install"
	daisyChecksums = `printf '%s  %s\n' '$(DAISYUI_SHA256)' daisyui.mjs '$(DAISYUI_THEME_SHA256)' daisyui-theme.mjs`
	migrate        = "github.com/golang-migrate/migrate/v4/cmd/migrate"
	sqlc           = "github.com/sqlc-dev/sqlc/cmd/sqlc"
	air            = "github.com/air-verse/air"
)

func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

func releaseURL(raw string) bool {
	value := unquote(raw)
	if strings.ContainsAny(value, "${} \\;|&'\"`<>()*?![]") {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.ContainsAny(u.Path, "${} \\;|&") || strings.Contains(strings.ToLower(u.Path), "latest") {
		return false
	}
	if _, suffix, ok := strings.Cut(u.Path, "/releases/download/"); ok {
		tag, asset, ok := strings.Cut(suffix, "/")
		return ok && asset != "" && (exactRelease.MatchString(tag) || exactRelease.MatchString("v"+tag))
	}
	return archiveVersion.MatchString(u.Path)
}

func hasFetch(s string) bool {
	// Normalise common argv spelling variants before classifying; the admitted
	// syntax still has to prove what command and output will actually be used.
	words := shellUnquote.Replace(resolveShellWords(strings.ReplaceAll(s, "\\\n", "")))
	return fetchWord.MatchString(apkInstall.ReplaceAllString(words, " ")) || strings.Contains(strings.ToLower(s), "releases/latest")
}

// Resolve simple command aliases for detection only. A match found through
// indirection must still satisfy the stricter, literal verification grammar.
func resolveShellWords(s string) string {
	values := map[string]string{}
	for _, m := range shellAssignment.FindAllStringSubmatch(s, -1) {
		values[m[1]] += " " + shellUnquote.Replace(m[2])
	}
	return shellVariable.ReplaceAllStringFunc(s, func(ref string) string {
		m := shellVariable.FindStringSubmatch(ref)
		if value, ok := values[m[1]+m[2]]; ok {
			return strings.TrimSpace(value)
		}
		return ref
	})
}

func checkFetch(l location) error {
	if !hasFetch(l.text) {
		return nil
	}
	command := strings.TrimSpace(l.text)
	args := simpleDownload.FindStringSubmatch(strings.TrimPrefix(flat(command), "set -e; "))
	if args != nil && !strings.Contains(command, "\n") {
		for _, pair := range [][2]int{{1, 2}, {4, 3}, {5, 6}} {
			if args[pair[0]] != "" && args[pair[0]] == args[8] && releaseURL(args[pair[1]]) {
				return nil
			}
		}
	}
	return l.err("download requires an exact release URL and mandatory sha256 check of its own output (supported form: fetch && echo 'HASH FILE' | sha256sum -c)")
}

type makeRecipe struct {
	location
	target string
}

func findRecipes(src string) ([]makeRecipe, map[string]location, map[string][]string, error) {
	raw := strings.Split(src, "\n")
	vars := map[string]location{}
	// rules accumulates each target's prerequisites over all its rule lines.
	rules := map[string][]string{}
	var recipes []makeRecipe
	var target string
	for i := 0; i < len(raw); i++ {
		l := location{makefile, i + 1, strings.TrimSpace(raw[i])}
		recipe := strings.HasPrefix(raw[i], "\t")
		if l.text == "" || strings.HasPrefix(l.text, "#") {
			continue
		}
		for strings.HasSuffix(l.text, "\\") {
			i++
			if i == len(raw) {
				return nil, nil, nil, l.err("unfinished recipe continuation")
			}
			if recipe || strings.Contains(l.text, ";") {
				next := strings.TrimPrefix(raw[i], "\t")
				l.text = strings.TrimSuffix(l.text, "\\") + strings.TrimRight(next, " \t\r")
			} else {
				l.text = strings.TrimSpace(strings.TrimSuffix(l.text, "\\")) + " " + strings.TrimSpace(raw[i])
			}
		}
		if !recipe {
			if makeFetchDirective.MatchString(l.text) || strings.HasPrefix(l.text, "define ") || strings.HasPrefix(l.text, "override define ") || strings.HasPrefix(l.text, "$(eval ") {
				return nil, nil, nil, l.err("unsupported Make recipe or shell directive")
			}
			// Only the repository's optional environment include is in scope.
			if strings.HasPrefix(l.text, "include ") || strings.HasPrefix(l.text, "-include ") || strings.HasPrefix(l.text, "sinclude ") {
				if l.text != "-include .env" {
					return nil, nil, nil, l.err("unsupported Make include")
				}
				continue
			}
			if m := makeAssign.FindStringSubmatch(l.text); m != nil {
				if _, exists := vars[m[1]]; exists {
					return nil, nil, nil, l.err("duplicate Make assignment %s", m[1])
				}
				if strings.Contains(strings.SplitN(l.text, "=", 2)[0], "!") {
					return nil, nil, nil, l.err("unsupported shell assignment")
				}
				vars[m[1]] = location{makefile, l.line, uncomment(m[2])}
				continue
			}
			header, inline, hasInline := strings.Cut(l.text, ";")
			name, prereqs, isRule := strings.Cut(header, ":")
			if !isRule {
				continue
			}
			target = strings.TrimSpace(name)
			if strings.Contains(prereqs, "=") {
				return nil, nil, nil, l.err("unsupported target-specific download assignment")
			}
			// Make starts a comment at any #, so a commented prerequisite is no prerequisite.
			prereqs, _, _ = strings.Cut(prereqs, "#")
			deps := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(prereqs, ":"), "|", " "))
			for _, name := range strings.Fields(target) {
				rules[name] = append(rules[name], deps...)
			}
			if !hasInline {
				continue
			}
			l.text = strings.TrimSpace(inline)
		}
		if target == "" {
			return nil, nil, nil, l.err("recipe without target")
		}
		recipes = append(recipes, makeRecipe{l, target})
	}
	return recipes, vars, rules, nil
}

func expandMake(l location, vars map[string]location) (location, error) {
	for range len(vars) + 1 {
		next := makeVar.ReplaceAllStringFunc(l.text, func(s string) string {
			m := makeVar.FindStringSubmatch(s)
			if v, ok := vars[m[1]+m[2]]; ok {
				return v.text
			}
			return s
		})
		if next == l.text {
			return l, nil
		}
		l.text = next
		if len(l.text) > 65536 {
			break
		}
	}
	return l, l.err("unsupported recursive Make expansion")
}

func checkMake(src string) error {
	recipes, vars, rules, err := findRecipes(src)
	if err != nil {
		return err
	}
	for _, key := range []string{"DAISYUI_VERSION", "DAISYUI_SHA256", "DAISYUI_THEME_SHA256", "DAISYUI_CHECKSUMS"} {
		v, ok := vars[key]
		if !ok {
			return location{makefile, 1, ""}.err("missing %s owner", key)
		}
		valid := hash.MatchString(v.text)
		switch key {
		case "DAISYUI_VERSION":
			valid = exactRelease.MatchString(v.text)
		case "DAISYUI_CHECKSUMS":
			valid = v.text == daisyChecksums
		}
		if !valid {
			return v.err("invalid %s owner or checksum mapping", key)
		}
	}
	checked := false
	var ensure []string
	for _, recipe := range recipes {
		l := recipe.location
		if recipe.target == "daisyui-ensure" {
			ensure = append(ensure, flat(l.text))
		}
		if recipe.target == "daisyui-install" {
			expected := daisyStart
			for _, bundle := range []string{"daisyui.mjs", "daisyui-theme.mjs"} {
				expected += daisyCurl + bundle + `" ` + daisyURL + bundle + `"; `
			}
			expected += daisyFinish
			if checked || flat(strings.TrimPrefix(l.text, "@")) != flat(expected) {
				return l.err("daisyui-install must download both version-owned bundles and verify each staged output before publishing, with fatal failures")
			}
			checked = true
			continue
		}
		l, err = expandMake(l, vars)
		if err != nil {
			return err
		}
		command := strings.TrimLeft(l.text, "@+- \t")
		prefix := l.text[:len(l.text)-len(command)]
		l.text = command
		if strings.Contains(prefix, "-") && hasFetch(l.text) {
			return l.err("download requires fatal recipe failures")
		}
		if err := checkFetch(l); err != nil {
			return err
		}
		if buildsImage(l.text) && !verifiesDaisy(recipe.target, rules, vars) {
			return l.err("target %s builds an image without the daisyui-ensure prerequisite that verifies the DaisyUI bundles first", recipe.target)
		}
	}
	if !checked {
		return location{makefile, 1, ""}.err("missing daisyui-install recipe")
	}
	if strings.Join(ensure, "\n") != daisyEnsure {
		return location{makefile, 1, ""}.err("daisyui-ensure must verify both bundles against DAISYUI_CHECKSUMS and reinstall on mismatch")
	}
	return nil
}

// buildsImage reports whether a recipe builds a container image. Detection is
// deliberately broad (any container CLI and any build word, after Make and
// shell alias expansion and unquoting) so a new spelling fails closed.
func buildsImage(command string) bool {
	// Make passes $$ to the shell as $, so resolve shell aliases after it.
	shell := strings.ReplaceAll(strings.ReplaceAll(command, "\\\n", ""), "$$", "$")
	words := shellUnquote.Replace(resolveShellWords(shell))
	return containerCLI.MatchString(words) && buildWord.MatchString(words)
}

// verifiesDaisy reports whether target depends, directly or through other
// targets, on a recipe that verifies the pinned DaisyUI bundles. Make runs all
// prerequisites to completion before the target's own recipe, and a failed
// prerequisite stops the target.
func verifiesDaisy(target string, rules map[string][]string, vars map[string]location) bool {
	seen := map[string]bool{}
	queue := []string{target}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if seen[next] {
			continue
		}
		seen[next] = true
		for _, dep := range rules[next] {
			expanded, err := expandMake(location{makefile, 1, dep}, vars)
			if err != nil {
				return false
			}
			for _, name := range strings.Fields(expanded.text) {
				if name == "daisyui-ensure" || name == "daisyui-install" {
					return true
				}
				queue = append(queue, name)
			}
		}
	}
	return false
}

func installs(l location, found map[string]bool) error {
	text := strings.ReplaceAll(l.text, "\\\n", "")
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = uncomment(line)
	}
	resolvedLines := strings.Split(shellUnquote.Replace(resolveShellWords(strings.Join(lines, "\n"))), "\n")
	for i, line := range lines {
		resolved := resolvedLines[i]
		if !installWords.MatchString(resolved) {
			continue
		}
		parts := strings.Split(line, "&&")
		for j, normal := range strings.Split(resolved, "&&") {
			part := parts[j]
			if !installWords.MatchString(normal) {
				continue
			}
			match := simpleInstall.FindStringSubmatch(flat(part))
			at := location{l.file, l.line + i, part}
			if match == nil {
				return at.err("go install requires a supported command with an exact vX.Y.Z version")
			}
			for _, arg := range strings.Fields(match[1]) {
				if arg == "." || arg == ".." || strings.HasPrefix(arg, "./") || strings.HasPrefix(arg, "../") {
					continue
				}
				module, release, ok := strings.Cut(arg, "@")
				if !ok || !exactRelease.MatchString(release) {
					return at.err("go install %s requires an exact vX.Y.Z version", module)
				}
				found[module] = true
			}
		}
	}
	return nil
}

func checkDockerRuns(file string, runs []location) error {
	found := map[string]bool{}
	tw := false
	for _, run := range runs {
		if strings.HasPrefix(run.text, "[") || strings.Contains(run.text, "<<") {
			return run.err("unsupported Docker RUN form; use a shell instruction")
		}
		if tailwind.MatchString(flat(run.text)) {
			tw = true
		} else if err := checkFetch(run); err != nil {
			return err
		}
		if err := installs(run, found); err != nil {
			return err
		}
	}
	if !tw {
		return location{file, 1, ""}.err("missing pinned Tailwind RUN with checksums for arm64-musl and x64-musl")
	}
	if file == dev {
		return requireInstalls(location{file, 1, ""}, found, air, migrate)
	}
	return nil
}

func requireInstalls(l location, found map[string]bool, modules ...string) error {
	for _, module := range modules {
		if !found[module] {
			return l.err("missing go install %s", module)
		}
	}
	return nil
}

func checkWorkflowRuns(workflow, jobs *node, mapped bool) error {
	for name, job := range jobs.fields {
		if job.field("steps") == nil && job.field("uses") != nil && (!mapped || name != "test" && name != "docker" && name != "lint") {
			continue
		}
		entries, err := steps(job)
		if err != nil {
			return err
		}
		found := map[string]bool{}
		for _, step := range entries {
			if run := step.field("run"); run != nil {
				if !run.scalar() || strings.HasPrefix(run.text, "[") {
					return run.err("run must be a shell scalar")
				}
				l := location{run.file, run.line, run.text}
				if hasFetch(l.text) {
					// Explicit shell overrides can change the exit-status contract.
					for _, level := range []*node{workflow.field("defaults").field("run"), job.field("defaults").field("run"), step} {
						if shell := level.field("shell"); shell != nil && shell.text != "bash" && shell.text != "sh" {
							return shell.err("unsupported shell for checked download")
						}
					}
					l.text = strings.ReplaceAll(l.text, "\\\n", "")
					if err := checkFetch(l); err != nil {
						return err
					}
				}
				if err := installs(l, found); err != nil {
					return err
				}
			}
		}
		if mapped && name == "test" {
			if err := requireInstalls(location{job.file, job.line, ""}, found, migrate, sqlc); err != nil {
				return err
			}
		}
	}
	return nil
}
