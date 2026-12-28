// Package browser manages a shared headless Chrome instance.
package browser

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

// Manager holds the shared browser.
type Manager struct {
	mu      sync.Mutex
	browser *rod.Browser
}

var instance = &Manager{}

// Get returns the shared manager.
func Get() *Manager { return instance }

func (m *Manager) launch() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.browser != nil {
		return nil
	}

	path, found := launcher.LookPath()
	if !found {
		var err error
		if path, err = launcher.NewBrowser().Get(); err != nil {
			return fmt.Errorf("install Chrome: %w", err)
		}
	}

	u, err := launcher.New().
		Bin(path).
		Headless(true).
		NoSandbox(true).
		Set("disable-gpu").
		Set("disable-dev-shm-usage").
		Launch()
	if err != nil {
		return fmt.Errorf("launch Chrome: %w", err)
	}

	b := rod.New().ControlURL(u)
	if err := b.Connect(); err != nil {
		return fmt.Errorf("connect to Chrome: %w", err)
	}
	m.browser = b
	return nil
}

// NewPage opens a blank page with a 30 second timeout.
func (m *Manager) NewPage(ctx context.Context) (*rod.Page, error) {
	if err := m.launch(); err != nil {
		return nil, err
	}
	page, err := m.browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		return nil, err
	}
	return page.Context(ctx).Timeout(30 * time.Second), nil
}

// Close shuts the browser down.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.browser != nil {
		_ = m.browser.Close()
		m.browser = nil
	}
}
