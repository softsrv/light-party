package buildpins_test

import (
	"fmt"
	"go/version"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	ci       = ".github/workflows/ci.yml"
	compose  = "compose.dev.yaml"
	prod     = "Dockerfile"
	dev      = "Dockerfile.dev"
	makefile = "Makefile"
	gomod    = "go.mod"
)

var required = []string{prod, dev, compose, ci, makefile, gomod}

type source map[string]string

func load(root string) (source, error) {
	names := append([]string(nil), required...)
	dir := filepath.Dir(ci)
	entries, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	for _, entry := range entries {
		name := filepath.ToSlash(filepath.Join(dir, entry.Name()))
		if name != ci && (strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")) {
			names = append(names, name)
		}
	}
	src := make(source, len(names))
	for _, name := range names {
		data, e := os.ReadFile(filepath.Join(root, name))
		if e != nil {
			return nil, fmt.Errorf("%s: %w", name, e)
		}
		src[name] = string(data)
	}
	return src, nil
}

type location struct {
	file string
	line int
	text string
}

func (l location) err(msg string, args ...any) error {
	return (&node{file: l.file, line: l.line}).err(msg, args...)
}

func logical(file, src string) ([]location, error) {
	var out []location
	var current location
	for i, line := range strings.Split(src, "\n") {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			if key, _, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(text, "#")), "="); ok && strings.EqualFold(strings.TrimSpace(key), "escape") {
				return nil, location{file, i + 1, text}.err("unsupported Docker escape directive")
			}
			continue
		}
		if current.line == 0 {
			current = location{file, i + 1, ""}
		}
		part, continued := strings.CutSuffix(strings.TrimRight(line, " \t\r"), "\\")
		if current.text == "" {
			part = strings.TrimLeft(part, " \t")
		}
		current.text += part
		if continued {
			continue
		}
		out = append(out, current)
		current = location{}
	}
	if current.line != 0 {
		return nil, current.err("unfinished continuation")
	}
	return out, nil
}

var (
	imageRef       = regexp.MustCompile(`^([a-z0-9][a-z0-9._:/-]*):([A-Za-z0-9_][A-Za-z0-9_.-]*)@sha256:[a-f0-9]{64}$`)
	exactTag       = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:[-_][A-Za-z0-9][A-Za-z0-9_.-]*)?$`)
	postgresTag    = regexp.MustCompile(`^[0-9]+\.[0-9]+(?:-[A-Za-z0-9][A-Za-z0-9_.-]*)?$`)
	distrolessName = regexp.MustCompile(`^gcr\.io/distroless/static-debian[0-9]+$`)
	exactRelease   = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	exactGo        = regexp.MustCompile(`^go[0-9]+\.[0-9]+\.[0-9]+$`)
)

func pinnedImage(ref string) bool {
	m := imageRef.FindStringSubmatch(ref)
	return m != nil && (exactTag.MatchString(m[2]) || m[1] == "postgres" && postgresTag.MatchString(m[2]) || distrolessName.MatchString(m[1]) && m[2] == "nonroot")
}

func namedImage(n *node, key string, repository func(string) bool) (*node, error) {
	image, err := n.require(key)
	if err != nil {
		return nil, err
	}
	ref := imageRef.FindStringSubmatch(image.text)
	if ref == nil || !pinnedImage(image.text) || !repository(ref[1]) {
		return nil, image.err("%s must name the pinned external image", key)
	}
	return image, nil
}

func named(name string) func(string) bool { return func(s string) bool { return s == name } }

type docker struct {
	goImage        location
	runs           []location
	localToolchain bool
}

func dockerfile(file, src string) (docker, error) {
	var d docker
	lines, err := logical(file, src)
	if err != nil {
		return d, err
	}
	stages := map[string]bool{}
	runtime := false
	for _, l := range lines {
		words := strings.Fields(l.text)
		switch strings.ToUpper(words[0]) {
		case "FROM":
			args := words[1:]
			if len(args) > 0 && strings.HasPrefix(args[0], "--platform=") {
				args = args[1:]
			}
			if len(args) != 1 && (len(args) != 3 || !strings.EqualFold(args[1], "as")) {
				return d, l.err("unsupported FROM")
			}
			ref := args[0]
			m := imageRef.FindStringSubmatch(ref)
			if !pinnedImage(ref) && ref != "scratch" && !stages[strings.ToLower(ref)] {
				return d, l.err("FROM requires an exact version and sha256 digest: %s", ref)
			}
			if m != nil && m[1] == "golang" && (file == dev || len(args) == 3 && strings.EqualFold(args[2], "builder")) {
				if d.goImage.line != 0 {
					return d, l.err("duplicate mapped Go FROM")
				}
				d.goImage = location{file, l.line, m[2]}
			}
			if m != nil && distrolessName.MatchString(m[1]) && m[2] == "nonroot" {
				runtime = true
			}
			if len(args) == 3 {
				stage := strings.ToLower(args[2])
				if stages[stage] {
					return d, l.err("duplicate FROM stage %s", stage)
				}
				stages[stage] = true
			}
		case "SHELL":
			return d, l.err("unsupported Docker SHELL override")
		case "RUN":
			d.runs = append(d.runs, location{file, l.line, strings.TrimSpace(l.text[len(words[0]):])})
		case "ENV":
			for _, arg := range words[1:] {
				if value, ok := strings.CutPrefix(arg, "GOTOOLCHAIN="); ok {
					if value != "local" {
						return d, l.err("GOTOOLCHAIN must be local")
					}
					d.localToolchain = true
				}
			}
		}
	}
	if d.goImage.line == 0 {
		return d, location{file, 1, ""}.err("missing mapped Go FROM")
	}
	if file == prod && !runtime {
		return d, location{file, 1, ""}.err("missing mapped Distroless FROM")
	}
	return d, nil
}

func mapping(n *node, key string) (*node, error) {
	child, err := n.require(key)
	if err != nil {
		return nil, err
	}
	if child.fields == nil {
		return nil, child.err("%s must be a mapping", key)
	}
	return child, nil
}

func composeImages(root *node) (*node, error) {
	services, err := mapping(root, "services")
	if err != nil {
		return nil, err
	}
	var pg *node
	for key, service := range services.fields {
		if service.fields == nil {
			return nil, service.err("service %s must be a mapping", key)
		}
		image, build := service.field("image"), service.field("build")
		if build != nil && (build.fields == nil && (!build.scalar() || build.text == "" || build.text == "null" || build.text == "~" || strings.HasPrefix(build.text, "["))) {
			return nil, build.err("unsupported build declaration in %s", key)
		}
		switch key {
		case "postgres", "smtp4dev":
			if build != nil {
				return nil, build.err("mapped external service %s cannot have a build exemption", key)
			}
			repo := key
			if key == "smtp4dev" {
				repo = "rnwood/smtp4dev"
			}
			image, err = namedImage(service, "image", named(repo))
			if err != nil {
				return nil, err
			}
			if key == "postgres" {
				pg = image
			}
		}
		if build == nil && (image == nil || !pinnedImage(image.text)) {
			if image == nil {
				image = service
			}
			return nil, image.err("service %s image requires an exact version and sha256 digest", key)
		}
	}
	for _, name := range []string{"postgres", "smtp4dev", "app"} {
		service, err := services.require(name)
		if err != nil {
			return nil, err
		}
		if _, err := service.require("image"); err != nil {
			return nil, err
		}
	}
	return pg, nil
}

func workflowImages(jobs *node) error {
	for name, job := range jobs.fields {
		if job.fields == nil {
			return job.err("job %s must be a mapping", name)
		}
		if services := job.field("services"); services != nil {
			if services.fields == nil {
				return services.err("services must be a mapping")
			}
			for key, service := range services.fields {
				image, err := service.require("image")
				if err != nil {
					return err
				}
				if !pinnedImage(image.text) {
					return image.err("service %s image requires an exact version and sha256 digest", key)
				}
			}
		}
		if container := job.field("container"); container != nil {
			if container.fields != nil {
				image, err := container.require("image")
				if err != nil {
					return err
				}
				container = image
			}
			if !pinnedImage(container.text) {
				return container.err("job container image requires an exact version and sha256 digest")
			}
		}
	}
	return nil
}

var runnerLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
var ubuntuRelease = regexp.MustCompile(`^ubuntu-[0-9]+\.[0-9]+$`)

func runners(jobs *node, mapped bool) error {
	for name, job := range jobs.fields {
		required := mapped && (name == "lint" || name == "test" || name == "docker")
		run := job.field("runs-on")
		if run == nil {
			if !required && job.field("uses") != nil {
				continue
			}
			return job.err("job %s missing runs-on", name)
		}
		labels := []string{run.text}
		switch {
		case run.items != nil:
			labels = nil
			for _, item := range run.items {
				labels = append(labels, item.text)
			}
		case strings.HasPrefix(run.text, "[") && strings.HasSuffix(run.text, "]"):
			labels = strings.Split(run.text[1:len(run.text)-1], ",")
		}
		for _, label := range labels {
			label = unquote(strings.TrimSpace(label))
			if !runnerLabel.MatchString(label) || strings.HasSuffix(strings.ToLower(label), "-latest") {
				return run.err("job %s has floating or unresolved runs-on label %q", name, label)
			}
		}
		if len(labels) == 0 || required && !ubuntuRelease.MatchString(run.text) {
			return run.err("job %s requires a fixed Ubuntu runs-on release", name)
		}
	}
	return nil
}

func goOwner(src string) (string, error) {
	var baseline, owner string
	for i, line := range strings.Split(src, "\n") {
		text, _, _ := strings.Cut(line, "//")
		words := strings.Fields(text)
		if len(words) == 0 {
			continue
		}
		l := location{gomod, i + 1, text}
		switch words[0] {
		case "go":
			if baseline != "" || len(words) != 2 || !version.IsValid("go"+words[1]) {
				return "", l.err("missing, duplicate or invalid go language baseline")
			}
			baseline = "go" + words[1]
		case "toolchain":
			if owner != "" || len(words) != 2 || !exactGo.MatchString(words[1]) || !version.IsValid(words[1]) {
				return "", l.err("toolchain requires one exact Go patch")
			}
			owner = words[1]
		}
	}
	if owner == "" || baseline == "" || version.Compare(baseline, owner) > 0 {
		return "", location{gomod, 1, ""}.err("missing toolchain or go baseline, or go baseline exceeds toolchain")
	}
	return strings.TrimPrefix(owner, "go"), nil
}

func steps(job *node) ([]*node, error) {
	value, err := job.require("steps")
	if err != nil {
		return nil, err
	}
	if value.items == nil {
		return nil, value.err("steps must be a sequence")
	}
	for _, item := range value.items {
		if item.fields == nil {
			return nil, item.err("step must be a mapping")
		}
	}
	return value.items, nil
}

func action(job *node, repo string) (*node, error) {
	entries, err := steps(job)
	if err != nil {
		return nil, err
	}
	var match *node
	for _, step := range entries {
		if use := step.field("uses"); use != nil && strings.HasPrefix(strings.ToLower(use.text), repo+"@") {
			if match != nil {
				return nil, use.err("duplicate %s step", repo)
			}
			match = step
		}
	}
	if match == nil {
		return nil, job.err("missing %s step", repo)
	}
	return match, nil
}

func effectiveEnv(key string, levels ...*node) *node {
	for i := len(levels) - 1; i >= 0; i-- {
		if value := levels[i].field("env").field(key); value != nil {
			return value
		}
	}
	return nil
}

func checkSetup(root, job *node) error {
	step, err := action(job, "actions/setup-go")
	if err != nil {
		return err
	}
	with, err := mapping(step, "with")
	if err != nil {
		return err
	}
	file := with.field("go-version-file")
	if file == nil || file.text != gomod || with.field("go-version") != nil || with.field("check-latest") != nil && with.field("check-latest").text != "false" {
		return with.err("setup-go must select Go solely through go-version-file: go.mod")
	}
	entries, err := steps(job)
	if err != nil {
		return err
	}
	for _, current := range entries {
		value := effectiveEnv("GOTOOLCHAIN", root, job, current)
		if value == nil || value.text != "local" {
			return current.err("GOTOOLCHAIN must be local")
		}
	}
	return nil
}

func ciPostgres(jobs *node) (*node, error) {
	test, err := jobs.require("test")
	if err != nil {
		return nil, err
	}
	services, err := mapping(test, "services")
	if err != nil {
		return nil, err
	}
	pg, err := services.require("postgres")
	if err != nil {
		return nil, err
	}
	return namedImage(pg, "image", named("postgres"))
}

func check(src source) error {
	for _, name := range required {
		if strings.TrimSpace(src[name]) == "" {
			return fmt.Errorf("%s: missing or empty required input", name)
		}
	}
	owner, err := goOwner(src[gomod])
	if err != nil {
		return err
	}
	for _, name := range []string{prod, dev} {
		d, e := dockerfile(name, src[name])
		if e != nil {
			return e
		}
		if d.goImage.text != owner+"-alpine" {
			return d.goImage.err("Go FROM must match go.mod toolchain %s", owner)
		}
		if !d.localToolchain {
			return d.goImage.err("missing GOTOOLCHAIN=local")
		}
		if e := checkDockerRuns(name, d.runs); e != nil {
			return e
		}
	}
	root, err := yaml(compose, src[compose])
	if err != nil {
		return err
	}
	pg, err := composeImages(root)
	if err != nil {
		return err
	}
	for name, text := range src {
		if filepath.ToSlash(filepath.Dir(name)) != filepath.Dir(ci) {
			continue
		}
		workflow, e := yaml(name, text)
		if e != nil {
			return e
		}
		jobs, e := mapping(workflow, "jobs")
		if e != nil {
			return e
		}
		if e := workflowImages(jobs); e != nil {
			return e
		}
		if e := runners(jobs, name == ci); e != nil {
			return e
		}
		if name == ci {
			for _, id := range []string{"lint", "test", "docker"} {
				if _, e := jobs.require(id); e != nil {
					return e
				}
			}
			for _, id := range []string{"lint", "test"} {
				if e := checkSetup(workflow, jobs.field(id)); e != nil {
					return e
				}
			}
			image, e := ciPostgres(jobs)
			if e != nil {
				return e
			}
			if image.text != pg.text {
				return image.err("Postgres image differs from %s", compose)
			}
			if e := checkLint(jobs.field("lint")); e != nil {
				return e
			}
		}
		if e := checkWorkflowRuns(workflow, jobs, name == ci); e != nil {
			return e
		}
	}
	return checkMake(src[makefile])
}

func checkLint(job *node) error {
	step, err := action(job, "golangci/golangci-lint-action")
	if err != nil {
		return err
	}
	with, err := mapping(step, "with")
	if err != nil {
		return err
	}
	if release := with.field("version"); release == nil || !exactRelease.MatchString(release.text) {
		return with.err("golangci-lint version must be an exact release")
	}
	return nil
}

func live(t *testing.T) source {
	t.Helper()
	src, err := load("..")
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestLivePins(t *testing.T) {
	if err := check(live(t)); err != nil {
		t.Fatal(err)
	}
}
