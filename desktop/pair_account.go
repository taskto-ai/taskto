package main

import (
	"context"
	"errors"
	"time"

	"taskto.ai/taskto/internal/nodereport"
)

const accountWait = 40 * time.Second

type whose string

const (
	whoseUnasked     whose = "unasked"
	whoseAsking      whose = "asking"
	whoseValid       whose = nodereport.CodeValid
	whoseRefused     whose = nodereport.CodeRefused
	whoseUnsupported whose = nodereport.CodeUnsupported
	whosePairingOff  whose = "pairing_off"
	whoseFailed      whose = "failed"
)

var errUnchecked = errors.New("account_unchecked")

type offerAccount struct {
	Whose   whose  `json:"whose"`
	Account string `json:"account"`
	Failure string `json:"failure"`
}

func (a offerAccount) mayAccept() bool {
	return a.Whose == whoseValid || a.Whose == whoseUnsupported
}

func (p *Panel) offer(link pairLink) {
	p.mu.Lock()
	p.forgetAccount()
	p.pending = &link
	p.offers++
	p.whose = offerAccount{Whose: whoseUnasked}
	offer := p.offers
	p.mu.Unlock()
	if !paired(p.stateDir) && link.Server == p.settings.load().Server {
		_ = p.AskWhose(offer)
	}
}

func (p *Panel) forgetAccount() {
	if p.stopAsking != nil {
		p.stopAsking()
	}
	p.stopAsking, p.whose = nil, offerAccount{}
}

func (p *Panel) AskWhose(offer int) error {
	if paired(p.stateDir) {
		return errPaired
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if offer != p.offers || p.pending == nil {
		return errOffer
	}
	if p.whose.Whose != whoseUnasked && p.whose.Whose != whoseFailed {
		return nil
	}
	ctx, stop := context.WithTimeout(context.Background(), accountWait)
	p.stopAsking, p.whose = stop, offerAccount{Whose: whoseAsking}
	link := *p.pending
	go func() {
		defer stop()
		found := p.findAccount(ctx, link)
		p.mu.Lock()
		defer p.mu.Unlock()
		if offer == p.offers && p.pending != nil {
			p.whose = found
		}
	}()
	return nil
}

func (p *Panel) findAccount(ctx context.Context, link pairLink) offerAccount {
	if p.pairingOff(link.Server) {
		return offerAccount{Whose: whosePairingOff}
	}
	if ctx.Err() != nil {
		return offerAccount{Whose: whoseFailed, Failure: errClient.Error()}
	}
	out, err := p.client.command(ctx, link.Code+"\n", "pair-account", "--server", link.Server, nodereport.Flag)
	if err != nil {
		return offerAccount{Whose: whoseFailed, Failure: err.Error()}
	}
	reply, err := nodereport.Read[nodereport.PairingAccount](out)
	if err != nil {
		return offerAccount{Whose: whoseFailed, Failure: errReply.Error()}
	}
	return offerAccount{Whose: whose(reply.State), Account: reply.Account}
}

func (p *Panel) takeChecked(offer int) (*pairLink, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if offer != p.offers || p.pending == nil {
		return nil, errOffer
	}
	if !p.whose.mayAccept() {
		return nil, errUnchecked
	}
	link := p.pending
	p.pending = nil
	p.forgetAccount()
	return link, nil
}
