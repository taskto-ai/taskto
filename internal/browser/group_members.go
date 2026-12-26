package browser

type groupMember struct {
	uid     int
	dead    bool
	exiting bool
}

var groupMembers = listGroupMembers

func onlyEndingMembers(members []groupMember, uid int) bool {
	for _, m := range members {
		if !m.dead && (!m.exiting || m.uid != uid) {
			return false
		}
	}
	return len(members) > 0
}
