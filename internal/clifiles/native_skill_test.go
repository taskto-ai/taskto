package clifiles

import "testing"

func TestNativeSkillsStayOutOfWorkingCopies(t *testing.T) {
	for _, path := range []string{".agents/skills", "project/.Claude/skills/tool/scripts/a.sh", "repo/.agents/skills/tool/SKILL.md"} {
		if !nativeSkill(path) {
			t.Error(path)
		}
	}
	if nativeSkill("foo/.agents/skills-guide.md") {
		t.Fatal("ordinary file filtered")
	}
}
