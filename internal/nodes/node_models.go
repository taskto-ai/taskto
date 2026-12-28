//go:build linux || darwin || windows

package nodes

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/nodereport"
)

const (
	nodeModelKeyFile     = "model-key"
	nodeModelKeyMaxBytes = 1 << 10
)

var (
	errNodeModelProgram = errors.New("the program is ollama, lmstudio or other")
	errNodeModelNoKey   = errors.New("ollama takes no key")
	errNodeModelStated  = errors.New("a context size, tools and images are stated only for other, with a context of at least 1 token")
	errNodeModelKeyFile = errors.New("model-key is not valid: run taskto node model set again")
)

type NodeModelsFactory func(cliowner.Account, pairingMark) (*nodemodels.Models, error)

func NewNodeModelsFactory(state *NodeState) NodeModelsFactory {
	return func(account cliowner.Account, mark pairingMark) (*nodemodels.Models, error) {
		if err := adoptPairing(state.dir(), mark); err != nil {
			return nil, fmt.Errorf("check the model address against the pairing: %w", err)
		}
		return nodemodels.New(nodemodels.Config{
			Account:  account,
			Declared: func() (nodemodels.Declared, bool, error) { return NodeModel(state.dir()) },
			Hold:     WorkSwitch(state),
		})
	}
}

func (f NodeModelsFactory) start(account cliowner.Account, mark pairingMark) *nodemodels.Models {
	if f == nil || !account.Valid() {
		return nil
	}
	models, err := f(account, mark)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "taskto node: this computer's models are not available:", err)
		return nil
	}
	return models
}

func watchModels(models *nodemodels.Models, others func(*NodeLink), activity *activityBoard, idle *IdleProbe) func(*NodeLink) {
	activity.set("models", models.Activity)
	if idle != nil {
		idle.Add(models.Quiesce)
	}
	return func(link *NodeLink) {
		if others != nil {
			others(link)
		}
		models.Watch(link)
	}
}

func NodeModel(state nodeStateDir) (nodemodels.Declared, bool, error) {
	settings, err := peekNodeSettings(state)
	if err != nil || !settings.Model.set() {
		return nodemodels.Declared{}, false, err
	}
	declared := nodemodels.Declared{Program: settings.Model.Program, Address: settings.Model.Address, Stated: settings.Model.Stated}
	if declared.Program.TakesKey() {
		declared.Key, err = readNodeModelKey(state, declared.Address)
	}
	return declared, err == nil, err
}

func readNodeModelKey(state nodeStateDir, address netip.AddrPort) (nodemodels.Key, error) {
	data, found, err := readStateFile(state, nodeModelKeyFile, nodeModelKeyFile, nodeModelKeyMaxBytes)
	if err != nil || !found {
		return nodemodels.Key{}, err
	}
	keptFor, rest, _ := strings.Cut(string(data), "\n")
	key, err := nodemodels.ParseKey(strings.TrimSuffix(rest, "\n"))
	if err != nil {
		return nodemodels.Key{}, errNodeModelKeyFile
	}
	if keptFor != address.String() {
		return nodemodels.Key{}, nil
	}
	return key, nil
}

func SetNodeModel(state *NodeState, declared nodemodels.Declared) error {
	switch {
	case !declared.Program.Known():
		return errNodeModelProgram
	case !nodemodels.ValidAddress(declared.Address):
		return nodemodels.ErrAddress
	case declared.Key.Set() && !declared.Program.TakesKey():
		return errNodeModelNoKey
	case !declared.Stated.Fits(declared.Program):
		return errNodeModelStated
	}
	dir := state.dir()
	return changeNodeSettings(dir, func(settings *NodeSettings) error {
		if err := removeStateFile(dir, nodeModelKeyFile); err != nil {
			return err
		}
		if declared.Key.Set() {
			if err := saveStateFile(dir, nodeModelKeyFile, []byte(declared.Address.String()+"\n"+declared.Key.Reveal()+"\n")); err != nil {
				return err
			}
		}
		settings.Model = nodeModelAddress{Program: declared.Program, Address: declared.Address, Stated: declared.Stated}
		return nil
	})
}

func ClearNodeModel(state *NodeState) error {
	dir := state.dir()
	if err := changeNodeSettings(dir, func(settings *NodeSettings) error {
		settings.Model = nodeModelAddress{}
		return nil
	}); err != nil {
		return err
	}
	return removeStateFile(dir, nodeModelKeyFile)
}

func NodeModelReport(state *NodeState) (nodereport.Model, error) {
	declared, on, err := NodeModel(state.dir())
	if err != nil || !on {
		return nodereport.Model{}, err
	}
	return nodereport.Model{
		On: true, Program: string(declared.Program), Address: declared.Address.String(), Key: declared.Key.Set(),
		Context: declared.Stated.Context, Tools: declared.Stated.Tools, Images: declared.Stated.Images,
	}, nil
}

func DeclaredModel(state *NodeState) (nodemodels.Declared, bool, error) {
	return NodeModel(state.dir())
}
