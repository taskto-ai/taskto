package nodes

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const nodeJobStopAttempts = 3

var (
	errSessionJob      = errors.New("the node's job in the person's session did not show one process, one state and one plist path")
	errSessionJobStart = errors.New("the node's job in the person's session did not start")

	nodeJobPIDLine       = regexp.MustCompile(`(?m)^\tpid = ([0-9]{1,10})$`)
	nodeJobStateLine     = regexp.MustCompile(`(?m)^\tstate = (.{1,32})$`)
	nodeJobPathLine      = regexp.MustCompile(`(?m)^\tpath = (.{1,1000})$`)
	nodeJobArgumentsList = regexp.MustCompile(`(?m)^\targuments = \{\n((?:\t\t[^\n]+\n)+)\t\}$`)
)

type nodeJob struct {
	launchctl toolFunc
	within    func(context.Context) toolFunc
	domain    string
	target    string
	plist     string
	wait      daemonWait
}

type nodeJobState struct {
	pid   int32
	plist string
}

func parseJobPlist(printed string) (string, bool) {
	paths := nodeJobPathLine.FindAllStringSubmatch(printed, -1)
	if len(paths) != 1 {
		return "", false
	}
	return paths[0][1], true
}

func parseJobArguments(printed string) ([]string, bool) {
	lists := nodeJobArgumentsList.FindAllStringSubmatch(printed, -1)
	if len(lists) != 1 {
		return nil, false
	}
	var arguments []string
	for _, line := range strings.Split(strings.TrimSuffix(lists[0][1], "\n"), "\n") {
		arguments = append(arguments, strings.TrimPrefix(line, "\t\t"))
	}
	return arguments, true
}

func parseSessionJob(printed string) (nodeJobState, error) {
	pids := nodeJobPIDLine.FindAllStringSubmatch(printed, -1)
	states := nodeJobStateLine.FindAllStringSubmatch(printed, -1)
	plist, onePath := parseJobPlist(printed)
	if len(pids) != 1 || len(states) != 1 || !onePath || states[0][1] != "running" {
		return nodeJobState{}, errSessionJob
	}
	pid, err := strconv.ParseInt(pids[0][1], 10, 32)
	if err != nil || pid <= 1 {
		return nodeJobState{}, errSessionJob
	}
	return nodeJobState{pid: int32(pid), plist: plist}, nil
}

func (j nodeJob) exists() (bool, error) { return j.launchctl.domainExists(j.domain) }

func (j nodeJob) printed() (string, bool, error) { return j.launchctl.loaded(j.target) }

func (j nodeJob) current() (nodeJobState, error) {
	out, there, err := j.printed()
	if err != nil {
		return nodeJobState{}, err
	}
	if !there {
		return nodeJobState{}, errSessionJob
	}
	return parseSessionJob(out)
}

func (j nodeJob) tool(ctx context.Context) toolFunc {
	if j.within == nil {
		return j.launchctl
	}
	return j.within(ctx)
}

func (j nodeJob) start(beforeBootstrap func() error) (nodeJobState, error) {
	if err := j.stop(); err != nil {
		return nodeJobState{}, fmt.Errorf("remove a job under the node's label before the installed one is started: %w", err)
	}
	if err := beforeBootstrap(); err != nil {
		return nodeJobState{}, err
	}
	if _, err := j.launchctl("bootstrap", j.domain, j.plist); err != nil {
		return nodeJobState{}, errors.Join(errSessionJobStart, err)
	}
	for range j.wait.attempts {
		out, there, err := j.printed()
		if err != nil {
			return nodeJobState{}, err
		}
		if there {
			if state, err := parseSessionJob(out); err == nil {
				return state, nil
			}
		}
		j.wait.sleep(j.wait.interval)
	}
	return nodeJobState{}, errSessionJobStart
}

func (j nodeJob) stop() error { return j.stopWithin(context.Background()) }

func (j nodeJob) stopWithin(ctx context.Context) error {
	tool := j.tool(ctx)
	var last error
	for attempt := range nodeJobStopAttempts {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("stop the node's job: %w", errors.Join(err, last))
		}
		_, there, err := tool.loaded(j.target)
		if err == nil && !there {
			return nil
		}
		if err == nil {
			_, err = tool("bootout", j.target)
		}
		last = err
		if attempt < nodeJobStopAttempts-1 {
			j.wait.sleep(j.wait.interval)
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stop the node's job: %w", errors.Join(err, last))
	}
	if _, there, err := tool.loaded(j.target); err == nil && !there {
		return nil
	} else if err != nil {
		last = errors.Join(last, err)
	}
	return fmt.Errorf("stop the node's job: %w", errors.Join(errJobStillLoaded, last))
}
