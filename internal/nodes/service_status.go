//go:build linux || darwin || windows

package nodes

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/nodeactivity"
)

type ServiceState string

const (
	ServiceNone      ServiceState = "none"
	ServiceUser      ServiceState = "user"
	ServiceProtected ServiceState = "protected"
)

type ServiceStatus struct {
	State   ServiceState        `json:"state"`
	Active  bool                `json:"active"`
	Running []nodeactivity.Item `json:"running"`
}

const (
	serviceGoneText = "There is no service of this account to remove."
	serviceKeptText = "Removed the service and its copy of the program. The pairing, the settings, the shared folders, the CLIs' sign-ins and the browser profile were kept. The taskto app can run the node now, or run taskto node install to have the service again."

	workEndsWithin = 5 * time.Second
	workPoll       = 100 * time.Millisecond
)

var errServiceForeign = errors.New("nothing was changed: the service is not the one this version writes, so it was left alone. Stop and remove it the way it was made, then run this again")

type WorkRunningError struct{ Running []nodeactivity.Item }

func (e *WorkRunningError) Error() string {
	return "nothing was changed: work is running on this computer (" + describeWork(e.Running) + "). Wait for it, or stop it in taskto, then run this again. taskto node pause keeps new work from starting meanwhile"
}

var workWords = []struct {
	kind      nodeactivity.Kind
	one, many string
}{
	{nodeactivity.Turn, "agent turn", "agent turns"},
	{nodeactivity.Job, "background job", "background jobs"},
	{nodeactivity.SignIn, "sign-in", "sign-ins"},
	{nodeactivity.Terminal, "terminal", "terminals"},
	{nodeactivity.Browser, "agent browser", "agent browsers"},
	{nodeactivity.Model, "model reply", "model replies"},
}

func describeWork(running []nodeactivity.Item) string {
	var parts []string
	for _, word := range workWords {
		count := 0
		for _, item := range running {
			if item.Kind == word.kind {
				count++
			}
		}
		switch count {
		case 0:
		case 1:
			parts = append(parts, "1 "+word.one)
		default:
			parts = append(parts, fmt.Sprintf("%d %s", count, word.many))
		}
	}
	return strings.Join(parts, ", ")
}

func liveBrowsers(state string) ([]nodeactivity.Item, error) {
	kinds, err := browser.Live(state)
	var items []nodeactivity.Item
	for _, kind := range kinds {
		items = append(items, nodeactivity.Item{Kind: nodeactivity.Browser, Name: string(kind)})
	}
	return items, err
}

type workReader func() ([]nodeactivity.Item, error)

func gatherWork(readers ...workReader) ([]nodeactivity.Item, error) {
	var all []nodeactivity.Item
	for _, read := range readers {
		items, err := read()
		if err != nil {
			return nil, fmt.Errorf("what runs on this computer could not be read: %w", err)
		}
		all = append(all, items...)
	}
	return nodeactivity.New(false, all).Running, nil
}

func countedWork(kind nodeactivity.Kind, count func(string) (int, error), dir string) workReader {
	return func() ([]nodeactivity.Item, error) {
		n, err := count(dir)
		return slices.Repeat([]nodeactivity.Item{{Kind: kind}}, n), err
	}
}

func refuseWhileWorking(read workReader, within time.Duration) error {
	deadline := time.Now().Add(within)
	for {
		running, err := read()
		if err != nil {
			return err
		}
		if len(running) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return &WorkRunningError{Running: running}
		}
		time.Sleep(workPoll)
	}
}
