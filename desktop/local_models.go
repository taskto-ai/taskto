package main

import (
	"errors"
	"net/netip"
	"regexp"
	"strconv"

	"taskto.ai/taskto/internal/nodereport"
)

const (
	modelOther      = "other"
	mostModelTokens = 1 << 40
)

var (
	modelTakesKey = map[string]bool{"ollama": false, "lmstudio": true, modelOther: true}
	modelKeyShape = regexp.MustCompile(`^[!-~]{16,512}$`)
	modelHosts    = map[netip.Addr]bool{netip.AddrFrom4([4]byte{127, 0, 0, 1}): true, netip.IPv6Loopback(): true}
)

var (
	errModelProgram = errors.New("model_program")
	errModelAddress = errors.New("model_address")
	errModelKey     = errors.New("model_key")
	errModelContext = errors.New("model_context")
)

type LocalModel = nodereport.Model

type LocalModelCheck = nodereport.ModelCheck

func (p *Panel) LocalModel() (LocalModel, error) { return ask[LocalModel](p, "model", "show") }

func (p *Panel) CheckLocalModel() (LocalModelCheck, error) {
	return ask[LocalModelCheck](p, "model", "check")
}

func (p *Panel) SetLocalModel(program, address, key string, context int64, tools, images bool) error {
	takesKey, known := modelTakesKey[program]
	if !known {
		return errModelProgram
	}
	at, err := netip.ParseAddrPort(address)
	if err != nil || !modelHosts[at.Addr()] || at.Port() == 0 {
		return errModelAddress
	}
	args, input := []string{"model", "set", program, "--address", at.String()}, ""
	if key != "" {
		if !takesKey || !modelKeyShape.MatchString(key) {
			return errModelKey
		}
		args, input = append(args, "--key-stdin"), key+"\n"
	}
	stated, err := statedOfModels(program, context, tools, images)
	if err != nil {
		return err
	}
	_, err = p.run(input, append(args, stated...)...)
	return err
}

func statedOfModels(program string, context int64, tools, images bool) ([]string, error) {
	if context == 0 && !tools && !images {
		return nil, nil
	}
	if program != modelOther {
		return nil, errModelProgram
	}
	if context < 0 || context > mostModelTokens {
		return nil, errModelContext
	}
	var args []string
	if context != 0 {
		args = append(args, "--context", strconv.FormatInt(context, 10))
	}
	if tools {
		args = append(args, "--tools")
	}
	if images {
		args = append(args, "--images")
	}
	return args, nil
}

func (p *Panel) TurnOffLocalModel() error {
	_, err := p.run("", "model", "off")
	return err
}
