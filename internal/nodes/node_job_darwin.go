package nodes

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

var (
	errSessionJob      = errors.New("the node's job in the person's session did not show one process, one state and one plist path")
	errSessionJobStart = errors.New("the node's job in the person's session did not start")

	nodeJobPIDLine   = regexp.MustCompile(`(?m)^\tpid = ([0-9]{1,10})$`)
	nodeJobStateLine = regexp.MustCompile(`(?m)^\tstate = (.{1,32})$`)
	nodeJobPathLine  = regexp.MustCompile(`(?m)^\tpath = (.{1,1000})$`)
)

type nodeJob struct {
	launchctl toolFunc
	domain    string
	target    string
	plist     string
	wait      daemonWait
}

type nodeJobState struct {
	pid   int32
	plist string
}

func parseSessionJob(printed string) (nodeJobState, error) {
	pids := nodeJobPIDLine.FindAllStringSubmatch(printed, -1)
	states := nodeJobStateLine.FindAllStringSubmatch(printed, -1)
	paths := nodeJobPathLine.FindAllStringSubmatch(printed, -1)
	if len(pids) != 1 || len(states) != 1 || len(paths) != 1 || states[0][1] != "running" {
		return nodeJobState{}, errSessionJob
	}
	pid, err := strconv.ParseInt(pids[0][1], 10, 32)
	if err != nil || pid <= 1 {
		return nodeJobState{}, errSessionJob
	}
	return nodeJobState{pid: int32(pid), plist: paths[0][1]}, nil
}

func (j nodeJob) exists() (bool, error) { return j.launchctl.domainExists(j.domain) }

func (j nodeJob) printed() (string, bool, error) { return j.launchctl.loaded(j.target) }

func (j nodeJob) start() (nodeJobState, error) {
	if _, there, err := j.printed(); err != nil {
		return nodeJobState{}, err
	} else if !there {
		if _, err = j.launchctl("bootstrap", j.domain, j.plist); err != nil {
			return nodeJobState{}, err
		}
	}
	if _, err := j.launchctl("kickstart", "-k", j.target); err != nil {
		return nodeJobState{}, err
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

func (j nodeJob) stop() error {
	if _, there, err := j.printed(); err != nil || !there {
		return err
	}
	if _, err := j.launchctl("bootout", j.target); err != nil {
		return fmt.Errorf("stop the node's job: %w", err)
	}
	return nil
}
