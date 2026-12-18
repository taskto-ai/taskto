package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

type DoctorCheck string

type DoctorState string

const (
	DoctorOK         DoctorState = "ok"
	DoctorFailed     DoctorState = "failed"
	DoctorNotChecked DoctorState = "not-checked"
	DoctorNeedsAdmin DoctorState = "needs-admin"
)

var doctorChecks = []DoctorCheck{
	"install-kind", "privileges", "platform", "service-manager", "uac", "install", "program", "service", "unit",
	"linger", "state", "credential", "clis", "chrome", "display", "awake", "git", "handoff", "account", "accounts",
	"records", "supervisor", "gate-state", "gate-hidden", "gate-rights", "gate-process", "session", "log", "sandbox",
	"sip", "background-items", "node-token", "process-protection",
}

var doctorStates = []DoctorState{DoctorOK, DoctorFailed, DoctorNotChecked, DoctorNeedsAdmin}

func DoctorChecks() []DoctorCheck { return slices.Clone(doctorChecks) }

func DoctorStates() []DoctorState { return slices.Clone(doctorStates) }

const (
	doctorReplyLimit = 4 << 10
	doctorWait       = 20 * time.Second
	doctorStaleAfter = 30 * time.Minute
)

type DoctorLine struct {
	Check DoctorCheck `json:"check"`
	State DoctorState `json:"state"`
}

type doctorReply struct {
	Checks []DoctorLine `json:"checks"`
}

var errBadDoctor = errors.New("nodes: the node's reply is not a doctor report")

func validDoctor(lines []DoctorLine) bool {
	if len(lines) == 0 || len(lines) > len(doctorChecks) {
		return false
	}
	seen := make(map[DoctorCheck]bool, len(lines))
	for _, line := range lines {
		if !slices.Contains(doctorChecks, line.Check) || !slices.Contains(doctorStates, line.State) || seen[line.Check] {
			return false
		}
		seen[line.Check] = true
	}
	return true
}

func parseDoctor(body []byte) ([]DoctorLine, error) {
	var reply doctorReply
	if err := cliworker.DecodeStrict(bytes.NewReader(body), doctorReplyLimit, &reply); err != nil || !validDoctor(reply.Checks) {
		return nil, errBadDoctor
	}
	return reply.Checks, nil
}

var doctorAliases = map[string]DoctorCheck{
	"kind":           "install-kind",
	"install-kind":   "install-kind",
	"not-privileged": "privileges",
	"privileges":     "privileges",
	"kernel":         "platform",
	"platform":       "platform",
	"windows":        "platform",
	"systemd":        "service-manager",
	"keep-awake":     "awake",
	"awake":          "awake",
	"desktop":        "display",
	"display":        "display",
	"node-state":     "state",
	"node-session":   "session",
}

func doctorCheckOf(code string) (DoctorCheck, bool) {
	if check, ok := doctorAliases[code]; ok {
		return check, true
	}
	check := DoctorCheck(code)
	return check, slices.Contains(doctorChecks, check)
}

func doctorStateOf(word string) DoctorState {
	switch word {
	case "ok":
		return DoctorOK
	case "failed":
		return DoctorFailed
	case "needs-admin", "needs-root":
		return DoctorNeedsAdmin
	}
	return DoctorNotChecked
}

func doctorLinesOf(pairs [][2]string) []DoctorLine {
	var out []DoctorLine
	seen := map[DoctorCheck]bool{}
	for _, pair := range pairs {
		check, ok := doctorCheckOf(pair[0])
		if !ok || seen[check] {
			continue
		}
		seen[check] = true
		out = append(out, DoctorLine{Check: check, State: doctorStateOf(pair[1])})
	}
	return out
}

func parseDoctorJSON(data []byte) ([]DoctorLine, error) {
	var report struct {
		Checks []struct {
			Code   string `json:"code"`
			Result string `json:"result"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, err
	}
	pairs := make([][2]string, len(report.Checks))
	for i, c := range report.Checks {
		pairs[i] = [2]string{c.Code, c.Result}
	}
	return doctorLinesOf(pairs), nil
}

var localDoctor = nodeLocalDoctor

func doctorMount() nodeMount {
	return func(mux *http.ServeMux) {
		mux.HandleFunc("/doctor", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			lines := localDoctor(r.Context())
			if !validDoctor(lines) {
				lines = nil
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			if lines == nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(doctorReply{Checks: lines})
		})
	}
}

func fetchDoctor(ctx context.Context, cc roundTripper, wait time.Duration) ([]DoctorLine, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/doctor", nil)
	if err != nil {
		return nil, err
	}
	resp, err := cc.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errBadDoctor
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, doctorReplyLimit+1))
	if err != nil || len(body) > doctorReplyLimit {
		return nil, errBadDoctor
	}
	return parseDoctor(body)
}
