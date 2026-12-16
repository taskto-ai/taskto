//go:build linux || darwin

package nodes

import (
	"strings"
	"testing"
)

const validSupervisorMetadata = `{"gate_uid":100,"gate_gid":101,"node_uid":102,"node_gid":103,"node_home":"/home/person"}`

func TestSupervisorMetadataDecode(t *testing.T) {
	if _, err := decodeSupervisorMetadata([]byte(validSupervisorMetadata)); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{
		`{}`, validSupervisorMetadata + `{}`, strings.Replace(validSupervisorMetadata, `"gate_uid":100`, `"gate_uid":100,"gate_uid":101`, 1),
		strings.Replace(validSupervisorMetadata, `"gate_uid":100`, `"other":100`, 1), strings.Replace(validSupervisorMetadata, `100`, `null`, 1),
		strings.Replace(validSupervisorMetadata, `100`, `0`, 1), strings.Replace(validSupervisorMetadata, `100`, `4294967295`, 1),
		strings.Replace(validSupervisorMetadata, `"node_uid":102`, `"node_uid":100`, 1), strings.Replace(validSupervisorMetadata, `"node_gid":103`, `"node_gid":101`, 1),
		strings.Replace(validSupervisorMetadata, `/home/person`, `home/person`, 1), strings.Replace(validSupervisorMetadata, `/home/person`, `/home/../person`, 1), strings.Replace(validSupervisorMetadata, `/home/person`, `/`, 1),
	} {
		if _, err := decodeSupervisorMetadata([]byte(data)); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}
