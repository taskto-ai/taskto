package privcheck

import (
	"encoding/binary"
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	ErrToken           = errors.New("the Windows token is privileged or could not be verified")
	ErrPolicy          = errors.New("cannot verify the Windows elevation policy")
	ErrDisabledUAC     = errors.New("the Windows UAC policy is disabled")
	ErrSilentElevation = errors.New("the Windows policy permits elevation without a prompt")
)

func tokenNumber(token windows.Token, class uint32) (uint32, error) {
	var buf [4]byte
	var n uint32
	if windows.GetTokenInformation(token, class, &buf[0], 4, &n) != nil || n != 4 {
		return 0, ErrToken
	}
	return binary.LittleEndian.Uint32(buf[:]), nil
}

func Session(token windows.Token) (uint32, error) {
	return tokenNumber(token, windows.TokenSessionId)
}

func Administrator(token windows.Token) bool {
	elevated, err := tokenNumber(token, windows.TokenElevation)
	if err != nil || elevated != 1 {
		return false
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return false
	}
	for _, g := range groups.AllGroups() {
		if g.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) && g.Attributes&windows.SE_GROUP_ENABLED != 0 && g.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 {
			return true
		}
	}
	return false
}

func privilegedGroup(sid string) bool {
	switch sid {
	case "S-1-5-32-544", "S-1-5-32-551", "S-1-5-32-549", "S-1-5-32-548", "S-1-5-32-550",
		"S-1-5-32-556", "S-1-5-32-578", "S-1-5-32-580":
		return true
	}
	parts := strings.Split(sid, "-")
	if len(parts) != 8 || !strings.HasPrefix(sid, "S-1-5-21-") {
		return false
	}
	return parts[7] == "512" || parts[7] == "519" || parts[7] == "518"
}

func limitedGroups(groups []windows.SIDAndAttributes) bool {
	for _, g := range groups {
		sid := g.Sid.String()
		if sid == "" || (privilegedGroup(sid) && !denyOnly(g.Attributes)) {
			return false
		}
	}
	return true
}

func denyOnly(attributes uint32) bool {
	return attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY != 0 && attributes&windows.SE_GROUP_ENABLED == 0
}

func limitedPrivileges(privs []windows.LUIDAndAttributes) bool {
	allowed := make(map[windows.LUID]bool, 5)
	for _, name := range []string{"SeChangeNotifyPrivilege", "SeShutdownPrivilege", "SeUndockPrivilege", "SeIncreaseWorkingSetPrivilege", "SeTimeZonePrivilege"} {
		var id windows.LUID
		if windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &id) != nil {
			return false
		}
		allowed[id] = true
	}
	for _, p := range privs {
		if !allowed[p.Luid] {
			return false
		}
	}
	return true
}

func tokenData(token windows.Token, class uint32) ([]byte, error) {
	var n uint32
	if !errors.Is(windows.GetTokenInformation(token, class, nil, 0, &n), windows.ERROR_INSUFFICIENT_BUFFER) || n < 4 || n > 1<<20 {
		return nil, ErrToken
	}
	buf := make([]byte, n)
	if windows.GetTokenInformation(token, class, &buf[0], n, &n) != nil {
		return nil, ErrToken
	}
	return buf[:n], nil
}

func limitedIntegrity(token windows.Token) bool {
	buf, err := tokenData(token, windows.TokenIntegrityLevel)
	if err != nil || len(buf) < int(unsafe.Sizeof(windows.Tokenmandatorylabel{})) {
		return false
	}
	sid := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0])).Label.Sid
	return sid != nil && sid.IsValid() && sid.IdentifierAuthority() == windows.SECURITY_MANDATORY_LABEL_AUTHORITY &&
		sid.SubAuthorityCount() == 1 && sid.SubAuthority(0) <= 8192
}

func ordinaryElevation(elevated, kind uint32) bool {
	const (
		defaultToken = 1
		limitedToken = 3
	)
	return elevated == 0 && (kind == defaultToken || kind == limitedToken)
}

func Ordinary(token windows.Token) error {
	elevated, err := tokenNumber(token, windows.TokenElevation)
	if err != nil {
		return ErrToken
	}
	ui, err := tokenNumber(token, windows.TokenUIAccess)
	if err != nil || ui != 0 {
		return ErrToken
	}
	kind, err := tokenNumber(token, windows.TokenElevationType)
	if err != nil || !ordinaryElevation(elevated, kind) || !limitedIntegrity(token) {
		return ErrToken
	}
	groups, err := token.GetTokenGroups()
	if err != nil || !limitedGroups(groups.AllGroups()) {
		return ErrToken
	}
	buf, err := tokenData(token, windows.TokenPrivileges)
	if err != nil || len(buf) < 4 {
		return ErrToken
	}
	n := binary.LittleEndian.Uint32(buf)
	if uint64(n)*uint64(unsafe.Sizeof(windows.LUIDAndAttributes{}))+4 != uint64(len(buf)) {
		return ErrToken
	}
	privs := make([]windows.LUIDAndAttributes, n)
	if _, err := binary.Decode(buf[4:], binary.LittleEndian, privs); err != nil || !limitedPrivileges(privs) {
		return ErrToken
	}
	return nil
}

func uacPolicy(read func(string) (uint64, uint32, error)) error {
	enabled, kind, err := read("EnableLUA")
	if err != nil || kind != registry.DWORD || enabled > 1 {
		return ErrPolicy
	}
	if enabled == 0 {
		return ErrDisabledUAC
	}
	prompt, kind, err := read("ConsentPromptBehaviorAdmin")
	if err != nil || kind != registry.DWORD || prompt > 5 {
		return ErrPolicy
	}
	if prompt == 0 {
		return ErrSilentElevation
	}
	return nil
}

func CheckUAC() error {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ErrPolicy
	}
	defer key.Close()
	return uacPolicy(key.GetIntegerValue)
}

func CheckNode(token windows.Token) error {
	if err := Ordinary(token); err != nil {
		return err
	}
	session, err := Session(token)
	if err != nil || session == 0 || session == ^uint32(0) {
		return ErrToken
	}
	return CheckUAC()
}

func Elevated() bool { return elevatedToken(windows.GetCurrentProcessToken()) }

func elevatedToken(token windows.Token) bool {
	elevated, err := tokenNumber(token, windows.TokenElevation)
	return err != nil || elevated != 0 || !limitedIntegrity(token)
}
