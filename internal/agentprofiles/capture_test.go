package agentprofiles

import (
	"errors"
	"testing"
)

func TestCaptureChecksTheChatAndEnabledProfileInTheCallersTransaction(t *testing.T) {
	d := fixture(t)
	ctx := t.Context()
	run(t, d, insertProfile, 1, "user", 1, nil, nil)
	run(t, d, insertProfile, 1, "workspace", nil, nil, nil)
	run(t, d, insertProfile, 2, "workspace", nil, nil, nil)
	run(t, d, `INSERT INTO agent_profiles(workspace_id,scope,space_id,space_generation,name,title,icon,description,instructions,skills_mode)
 SELECT workspace_id,'space',id,generation,'help','Help','file','Advice','Ask first','selected' FROM spaces WHERE id=5;
 UPDATE agent_profiles SET enabled=0 WHERE id=2;
 INSERT INTO skills(workspace_id,scope,name,title,description,body) VALUES (1,'workspace','sa','A','A','A'),(1,'workspace','sb','B','B','B');
 INSERT INTO agent_profile_skills VALUES(4,2,0),(4,1,1)`)
	capture := func(user, profile int64, commit bool) error {
		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		err = Capture(ctx, tx, 1, user, 1, profile)
		if err == nil && commit {
			return tx.Commit()
		}
		return err
	}
	for _, test := range [][2]int64{{2, 1}, {2, 2}, {2, 3}, {2, 999}, {1, 1}, {1, 4}} {
		if err := capture(test[0], test[1], true); !errors.Is(err, ErrNotFound) {
			t.Errorf("%v: %v", test, err)
		}
	}
	if err := CheckSelection(ctx, d, 1, 2, 4); err != nil {
		t.Fatal(err)
	}
	if err := capture(2, 4, false); err != nil {
		t.Fatal(err)
	}
	count(t, d, "conversation_agents", 0)
	run(t, d, "DELETE FROM space_members WHERE user_id=2")
	if err := CheckSelection(ctx, d, 1, 2, 4); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := capture(2, 4, true); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	run(t, d, "INSERT INTO space_members(space_id,user_id,role) VALUES(5,2,'viewer')")
	if err := capture(2, 4, true); err != nil {
		t.Fatal(err)
	}
	run(t, d, "UPDATE agent_profiles SET instructions='Changed',enabled=0; DELETE FROM agent_profiles")
	count(t, d, `conversation_agents WHERE profile_id IS NULL AND title='Help' AND icon='file' AND scope='space'
 AND space_id=5 AND instructions='Ask first' AND skills_mode='selected' AND skill_ids='[2,1]'`, 1)
	count(t, d, "conversations WHERE agent_id=42", 1)
}
