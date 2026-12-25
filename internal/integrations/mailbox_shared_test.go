package integrations

import (
	"testing"
	"time"
)

func TestASecondAppPublishedAfterItsApprovalOnASharedMailbox(t *testing.T) {
	m := newMailRig(t)
	first := m.live("First", ago(10*time.Hour))
	m.arrive("INBOX", "before the second approval", ago(8*time.Hour))
	second := m.draft("Second")
	m.approve(second)
	m.approvedAt(second, ago(6*time.Hour))
	m.arrive("INBOX", "read before the publication", ago(5*time.Hour))
	m.poll()
	m.polledAt(ago(4 * time.Hour))
	m.holds(first, "before the second approval", "read before the publication")
	m.holds(second)

	m.arrive("INBOX", "waiting at the publication", ago(3*time.Hour))
	m.publish(second)
	m.poll()
	m.arrive("INBOX", "after the publication", time.Now())
	m.poll()
	m.poll()
	m.holds(first, "before the second approval", "read before the publication", "waiting at the publication", "after the publication")
	m.holds(second, "waiting at the publication", "after the publication")
}

func TestASecondAppPublishedRightAfterItsApprovalMissesNoMail(t *testing.T) {
	m := newMailRig(t)
	first := m.live("First", ago(10*time.Hour))
	m.poll()
	m.polledAt(ago(9 * time.Hour))
	m.arrive("INBOX", "before the second approval", ago(8*time.Hour))
	second := m.live("Second", ago(6*time.Hour))
	m.arrive("INBOX", "after the approval", ago(5*time.Hour))
	m.poll()
	m.poll()
	m.holds(first, "before the second approval", "after the approval")
	m.holds(second, "after the approval")
}
