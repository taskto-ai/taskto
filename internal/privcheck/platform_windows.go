package privcheck

import (
	"errors"
	"math"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type machineRegistry struct{}

func (machineRegistry) DWord(path, name string) (uint32, bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil || value > math.MaxUint32 {
		return 0, false, errors.New("the value is not a DWORD")
	}
	return uint32(value), true, nil
}

func CurrentTokenFacts() (TokenFacts, error) {
	return FactsOf(windows.GetCurrentProcessToken())
}

func FactsOf(token windows.Token) (TokenFacts, error) {
	var f TokenFacts
	f.Elevated = token.IsElevated()
	kind, err := elevationType(token)
	if err != nil {
		return f, err
	}
	f.ElevationFull = kind == tokenElevationTypeFull
	if f.Integrity, err = integrity(token); err != nil {
		return f, err
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return f, err
	}
	for _, g := range groups.AllGroups() {
		f.Groups = append(f.Groups, Group{
			SID:      g.Sid.String(),
			Enabled:  g.Attributes&windows.SE_GROUP_ENABLED != 0,
			DenyOnly: g.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY != 0,
		})
	}
	if f.Privileges, err = heldPrivileges(token); err != nil {
		return f, err
	}
	return f, nil
}

func CurrentProblems() []string {
	facts, err := CurrentTokenFacts()
	if err != nil {
		return []string{"its token can't be read"}
	}
	problems := TokenProblems(facts)
	uac, err := ReadUAC(machineRegistry{})
	if err != nil {
		return append(problems, err.Error())
	}
	return append(problems, UACProblems(uac, facts.Administrator())...)
}
