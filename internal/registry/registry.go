// Package registry maps adapter names to factories, per port. Adapters
// register themselves in init(); the wiring builds the one the config names.
package registry

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
)

// Deps is what a factory may use besides its own options.
type Deps struct {
	Config  *config.Config
	Backend *cappbackend.Client
	Log     *slog.Logger
	Git     ports.GitProvider
	// Credentials and AppAuth are built before the runtime, which uses them.
	Credentials ports.CredentialProvider
	AppAuth     ports.AppAuthProvider
}

type factory func(Deps, yaml.Node) (any, error)

var (
	mu        sync.RWMutex
	factories = map[string]map[string]factory{}
)

// Register adds the factory for adapter name of port. It panics on a duplicate.
func Register[T any](port, name string, f func(Deps, yaml.Node) (T, error)) {
	mu.Lock()
	defer mu.Unlock()
	if factories[port] == nil {
		factories[port] = map[string]factory{}
	}
	if _, dup := factories[port][name]; dup {
		panic(fmt.Sprintf("registry: %s adapter %q registered twice", port, name))
	}
	factories[port][name] = func(d Deps, n yaml.Node) (any, error) { return f(d, n) }
}

// Build creates the adapter name of port with its options.
func Build[T any](port, name string, d Deps, opts yaml.Node) (T, error) {
	var zero T
	mu.RLock()
	f, ok := factories[port][name]
	known := make([]string, 0, len(factories[port]))
	for n := range factories[port] {
		known = append(known, n)
	}
	mu.RUnlock()
	if !ok {
		slices.Sort(known)
		return zero, fmt.Errorf("%s: no adapter %q (known: %s)", port, name, strings.Join(known, ", "))
	}
	v, err := f(d, opts)
	if err != nil {
		return zero, fmt.Errorf("%s/%s: %w", port, name, err)
	}
	t, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("%s/%s: adapter has type %T, which does not implement the port", port, name, v)
	}
	return t, nil
}
