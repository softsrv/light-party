package buildpins_test

import (
	"regexp"
	"strings"
)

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
