package accountdeletion

import (
	"testing"

	"taskto.ai/taskto/internal/agentprofiles"
)

func TestPurgeKeepsCompanyAgentWithoutCreator(t *testing.T) {
	w := newWorld(t)
	exec(t, w.db, `INSERT INTO agent_profiles(workspace_id,scope,user_id,name,title,description,instructions,created_by)
 VALUES (?,'user',?,'mine','Mine','Private','Personal guidance',?)`, w.ws, w.leaver, w.leaver)
	company := exec(t, w.db, `INSERT INTO agent_profiles(workspace_id,scope,name,title,description,instructions,created_by)
 VALUES (?,'workspace','company','Company','Shared','Shared guidance',?)`, w.ws, w.leaver)
	w.deleteAccount()
	if err := w.svc.Purge(t.Context(), w.leaver); err != nil {
		t.Fatal(err)
	}
	if w.count("SELECT count(*) FROM agent_profiles") != 1 || w.count("SELECT count(*) FROM agent_profiles WHERE id=? AND created_by IS NULL", company) != 1 {
		t.Fatal("wrong profiles after purge")
	}
	if err := agentprofiles.CheckSelection(t.Context(), w.db, w.ws, w.bob, company); err != nil {
		t.Fatal(err)
	}
}
