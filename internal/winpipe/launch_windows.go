package winpipe

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

type launchIdentity struct {
	PID     uint32
	Created windows.Filetime
	SID     string
	Session uint32
}

type launch struct {
	Name, Previous string
	Node, Gate     launchIdentity
}

func describeLaunch(id Identity) (launchIdentity, error) {
	if id.PID == 0 || id.Created == (windows.Filetime{}) || id.SID == nil || !id.SID.IsValid() ||
		!strings.HasPrefix(id.SID.String(), "S-1-5-21-") || id.SID.SubAuthorityCount() != 5 {
		return launchIdentity{}, ErrPeer
	}
	return launchIdentity{id.PID, id.Created, id.SID.String(), id.Session}, nil
}

func encodeLaunch(name, previous string, node, gate Identity) ([]byte, error) {
	if (previous != "unknown" && previous != "gone") || !ValidName(name) || node.Session == 0 || node.Session == ^uint32(0) || gate.Session != 0 || gate.PID == node.PID {
		return nil, ErrPeer
	}
	n, err := describeLaunch(node)
	if err != nil {
		return nil, err
	}
	g, err := describeLaunch(gate)
	if err != nil || g.SID == n.SID {
		return nil, ErrPeer
	}
	return json.Marshal(launch{name, previous, n, g})
}

func decodeLaunch(data []byte, name, previous string, node Identity) (Identity, error) {
	var l launch
	if json.Unmarshal(data, &l) != nil {
		return Identity{}, ErrPeer
	}
	sid, err := windows.StringToSid(l.Gate.SID)
	if err != nil {
		return Identity{}, ErrPeer
	}
	gate := Identity{l.Gate.PID, l.Gate.Created, sid, l.Gate.Session}
	want, err := encodeLaunch(name, previous, node, gate)
	if err != nil || !bytes.Equal(want, data) {
		return Identity{}, ErrPeer
	}
	return gate, nil
}

func PublishLaunch(name, previous string, node, gate Identity) (*os.File, error) {
	data, err := encodeLaunch(name, previous, node, gate)
	if err != nil {
		return nil, err
	}
	return winsec.PublishLaunch(strings.TrimPrefix(name, prefix), node.SID, data)
}

func LocalGate(name, previous string) (Identity, error) {
	if !ValidName(name) {
		return Identity{}, ErrPeer
	}
	node, err := Describe(windows.CurrentProcess(), windows.GetCurrentProcessToken())
	if err != nil {
		return Identity{}, ErrPeer
	}
	data, err := winsec.ReadLaunch(strings.TrimPrefix(name, prefix))
	if err != nil {
		return Identity{}, ErrPeer
	}
	return decodeLaunch(data, name, previous, node)
}
