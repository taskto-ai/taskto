package apitypes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var kept = map[string]struct {
	file  string
	tests []string
}{
	"taskto.ai/taskto/internal/access":    {"access/nonnull_test.go", []string{"TestAppAccessRolesAreNeverNil", "TestSpaceAccessRequestsAreNeverNil"}},
	"taskto.ai/taskto/internal/knowledge": {"knowledge/recent_test.go", []string{"TestRecentDocuments", "TestRecentFilesAreThoseThePersonCanReadNow"}},
	"taskto.ai/taskto/internal/dictation": {"dictation/nonnull_test.go", []string{"TestStatusListsAreNeverNil"}},
	"taskto.ai/taskto/internal/auth":      {"auth/nonnull_test.go", []string{"TestMeWorkspacesAreNeverNil", "TestOrganizationListsAreNeverNil"}},
	"taskto.ai/taskto/internal/waiting":   {"waiting/waiting_test.go", []string{"TestWaitingListsAreNeverNil"}},
	"taskto.ai/taskto/internal/boards":    {"boards/nonnull_test.go", []string{"TestCardListsAreNeverNil"}},
	"taskto.ai/taskto/internal/conversations": {
		"conversations/nonnull_test.go", []string{"TestEntriesPageListsAreNeverNil", "TestQuestionListIsNeverNil"},
	},
	"taskto.ai/taskto/internal/cliaccounts": {
		"cliaccounts/nonnull_test.go", []string{"TestSwitchingListsAreNeverNil", "TestComputerAgentsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/notifications": {
		"notifications/nonnull_test.go", []string{"TestEmptyInboxIsNeverNil"},
	},
	"taskto.ai/taskto/internal/nodes":       {"nodes/nonnull_test.go", []string{"TestNodeListsAreNeverNil", "TestNodeFolderListsAreNeverNil"}},
	"taskto.ai/taskto/internal/doccomments": {"server/doccomments_test.go", []string{"TestDocumentCommentListsAreNeverNil"}},
	"taskto.ai/taskto/internal/docpins":     {"server/docpins_test.go", []string{"TestDocumentPinsRespectAccessAndIdentity"}},
	"taskto.ai/taskto/internal/checklist":   {"checklist/checklist_test.go", []string{"TestTheStepsAreNeverNil"}},
	"taskto.ai/taskto/internal/desk": {
		"desk/nonnull_test.go", []string{"TestDeskListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/integrations": {
		"integrations/nonnull_test.go", []string{"TestIntegrationListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/gallery": {"gallery/nonnull_test.go", []string{"TestGalleryListsAreNeverNil"}},
	"taskto.ai/taskto/internal/whiteboard": {
		"whiteboard/nonnull_test.go", []string{"TestTheSnapshotsElementsAndViewAreNeverNil"},
	},
	"taskto.ai/taskto/internal/serversettings": {
		"serversettings/nonnull_test.go", []string{"TestServerSettingsListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/agentactivity": {"agentactivity/nonnull_test.go", []string{"TestTheReplyListsAreNeverNil"}},
	"taskto.ai/taskto/internal/offboarding":   {"offboarding/report_test.go", []string{"TestTheReportListsAreNeverNil"}},
	"taskto.ai/taskto/internal/memory":        {"conversations/memory_test.go", []string{"TestTheMemoryListsAreNeverNil"}},
	"taskto.ai/taskto/internal/scimgroups":    {"scimgroups/nonnull_test.go", []string{"TestMappingListsAreNeverNil"}},
	"taskto.ai/taskto/internal/agentpolicy":   {"agentpolicy/nonnull_test.go", []string{"TestAgentPolicyListsAreNeverNil"}},
	"taskto.ai/taskto/internal/agentprivate":  {"agentprivate/nonnull_test.go", []string{"TestMarkListsAreNeverNil"}},
	"taskto.ai/taskto/internal/vault":         {"server/vault_test.go", []string{"TestPersonalKeyIsolation", "TestSharedKeyGrants"}},
	"taskto.ai/taskto/internal/agentprofiles": {"agentprofiles/store_test.go", []string{"TestProfileListsAreNeverNil"}},
	"taskto.ai/taskto/internal/skills":        {"skills/nonnull_test.go", []string{"TestSkillListsAreNeverNil"}},
	"taskto.ai/taskto/internal/routines": {
		"routines/nonnull_test.go", []string{"TestRoutineListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/providers": {
		"providers/listed_test.go", []string{"TestASavedAccountKeepsItsListedModels"},
	},
	"taskto.ai/taskto/internal/publish": {
		"publish/nonnull_test.go", []string{"TestPublicationListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/workspacedirectory": {
		"workspacedirectory/nonnull_test.go", []string{"TestDirectoryListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/budgets": {
		"budgets/nonnull_test.go", []string{"TestBudgetListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/legalholds": {
		"legalholds/nonnull_test.go", []string{"TestLegalHoldListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/loadstats": {
		"loadstats/nonnull_test.go", []string{"TestLoadReportListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/starterpacks": {
		"starterpacks/nonnull_test.go", []string{"TestPlanListsAreNeverNil", "TestResultListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/adoption": {
		"adoption/nonnull_test.go", []string{"TestAdoptionListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/usageinvoices": {
		"usageinvoices/nonnull_test.go", []string{"TestInvoiceReportListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/apitypes": {
		"server/nonnull_test.go", []string{"TestHealthListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/usageprices": {
		"usageprices/nonnull_test.go", []string{"TestUsagePriceListsAreNeverNil"},
	},
	"taskto.ai/taskto/internal/apps": {
		"apps/nonnull_test.go",
		[]string{"TestAppListsAreNeverNil", "TestRecordDataIsNeverNil", "TestHomeListsAreNeverNil", "TestTemplateListsAreNeverNil", "TestPublicFormViewListsAreNeverNil", "TestPublicFormListIsNeverNil"},
	},
}

func TestNonNullFieldsAreKept(t *testing.T) {
	fields, err := NonNullFields(Roots())
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) == 0 {
		t.Fatal("no field is tagged nonnull: the check is not looking")
	}
	used := map[string]bool{}
	for _, f := range fields {
		pkg := f[:strings.LastIndex(f[:strings.LastIndex(f, ".")], ".")]
		k, ok := kept[pkg]
		if !ok {
			t.Errorf("%s is tagged nonnull and %s has no test that it is kept: add one and list it in kept", f, pkg)
			continue
		}
		used[pkg] = true
		src, err := os.ReadFile(filepath.Join("..", k.file))
		if err != nil {
			t.Errorf("%s: %v", pkg, err)
			continue
		}
		for _, name := range k.tests {
			if !strings.Contains(string(src), "func "+name+"(t *testing.T)") {
				t.Errorf("%s: %s has no test %s", pkg, k.file, name)
			}
		}
		if !strings.Contains(string(src), "nonnull.Require(") {
			t.Errorf("%s: %s never calls nonnull.Require", pkg, k.file)
		}
	}
	for pkg := range kept {
		if !used[pkg] {
			t.Errorf("%s has tests for nonnull fields, but none is tagged", pkg)
		}
	}
}
