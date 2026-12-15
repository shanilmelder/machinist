package factory

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/runner"
)

// Limits on a step's services.
const (
	maxServices        = 8
	maxServiceEnv      = 64
	maxServiceRunBytes = 16 << 10
	maxServiceEnvBytes = 16 << 10
	maxReadyTimeout    = 30 * time.Minute
)

var (
	// serviceName is a host name a step reaches the service by.
	serviceName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	// serviceEnvName is the name of a service's variable.
	serviceEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// parseServices reads a step's services.
func parseServices(services []ServiceSpec) ([]runner.Service, error) {
	if len(services) > maxServices {
		return nil, fmt.Errorf("services: a step has at most %d services", maxServices)
	}
	parsed := []runner.Service{}
	seen := map[string]bool{}
	for index, service := range services {
		name := strings.TrimSpace(service.Name)
		if !serviceName.MatchString(name) {
			return nil, fmt.Errorf("services: service %d: name %q must be a host name: lowercase letters, digits and dashes, starting with a letter", index+1, service.Name)
		}
		if seen[name] {
			return nil, fmt.Errorf("services: %s is listed twice", name)
		}
		seen[name] = true
		image := strings.TrimSpace(service.Image)
		if image == "" {
			return nil, fmt.Errorf("services: %s: image is required", name)
		}
		if err := config.ValidImage(image); err != nil {
			return nil, fmt.Errorf("services: %s: image: %w", name, err)
		}
		run := strings.TrimSpace(strings.ReplaceAll(service.Run, "\r\n", "\n"))
		if len(run) > maxServiceRunBytes || strings.ContainsRune(run, 0) {
			return nil, fmt.Errorf("services: %s: run must be text under %d KiB", name, maxServiceRunBytes>>10)
		}
		if len(service.Env) > maxServiceEnv {
			return nil, fmt.Errorf("services: %s: env has at most %d variables", name, maxServiceEnv)
		}
		size := 0
		for _, key := range slices.Sorted(maps.Keys(service.Env)) {
			value := service.Env[key]
			if !serviceEnvName.MatchString(key) {
				return nil, fmt.Errorf("services: %s: env: %q is not a variable name", name, key)
			}
			if strings.ContainsRune(value, 0) {
				return nil, fmt.Errorf("services: %s: env: %s holds a NUL byte", name, key)
			}
			size += len(key) + len(value)
		}
		if size > maxServiceEnvBytes {
			return nil, fmt.Errorf("services: %s: env must be under %d KiB", name, maxServiceEnvBytes>>10)
		}
		if service.Port < 0 || service.Port > 65535 {
			return nil, fmt.Errorf("services: %s: port must be 1 to 65535", name)
		}
		ready, err := parseDuration("services: "+name+": ready_timeout", service.ReadyTimeout)
		if err != nil {
			return nil, err
		}
		if ready > maxReadyTimeout {
			return nil, fmt.Errorf("services: %s: ready_timeout must be %s or less", name, maxReadyTimeout)
		}
		if ready > 0 && service.Port == 0 {
			return nil, fmt.Errorf("services: %s: ready_timeout is how long to wait for port; give it a port", name)
		}
		parsed = append(parsed, runner.Service{
			Name:               name,
			Image:              image,
			Run:                run,
			Env:                maps.Clone(service.Env),
			Port:               service.Port,
			ReadyTimeoutMillis: ready.Milliseconds(),
			Workspace:          service.Workspace,
		})
	}
	return parsed, nil
}

// uniqueServices refuses a group whose branches, which run at once, name the
// same service: both would answer to the one host name.
func uniqueServices(steps []runner.Step) error {
	for _, step := range steps {
		owner := map[string]string{}
		for _, branch := range step.Parallel {
			for _, service := range branch.Services {
				if other, ok := owner[service.Name]; ok {
					return fmt.Errorf("step %s: branches %s and %s both have a service %s; branches run at once, so give each its own name", step.Name, other, branch.Name, service.Name)
				}
				owner[service.Name] = branch.Name
			}
		}
	}
	return nil
}
