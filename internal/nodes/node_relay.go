package nodes

import "context"

type RelayReply struct {
	Status int
	Body   []byte
}

func (n *NodeLink) PostMCP(ctx context.Context, token, approval string, message []byte) (RelayReply, error) {
	body, err := encodeMCPBody(token, approval, message)
	if err != nil {
		return RelayReply{}, err
	}
	return n.relay(ctx, relayOpMCP, body)
}

func (n *NodeLink) PollApproval(ctx context.Context, token, approval string) (RelayReply, error) {
	body, err := encodePollBody(token, approval)
	if err != nil {
		return RelayReply{}, err
	}
	return n.relay(ctx, relayOpApproval, body)
}

func (n *NodeLink) relay(ctx context.Context, op byte, body []byte) (RelayReply, error) {
	reply, err := n.Request(ctx, op, body)
	if err != nil {
		return RelayReply{}, err
	}
	return decodeRelayReply(reply)
}
