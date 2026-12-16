package privcheck

import "errors"

const uacPath = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`

type Registry interface {
	DWord(path, name string) (value uint32, found bool, err error)
}

type UACSettings struct {
	EnableLUA       uint32
	EnableLUASet    bool
	ConsentAdmin    uint32
	ConsentAdminSet bool
}

var ErrUACUnreadable = errors.New("the User Account Control settings can't be read")

func ReadUAC(r Registry) (UACSettings, error) {
	var s UACSettings
	var err error
	if s.EnableLUA, s.EnableLUASet, err = r.DWord(uacPath, "EnableLUA"); err != nil {
		return UACSettings{}, ErrUACUnreadable
	}
	if s.ConsentAdmin, s.ConsentAdminSet, err = r.DWord(uacPath, "ConsentPromptBehaviorAdmin"); err != nil {
		return UACSettings{}, ErrUACUnreadable
	}
	return s, nil
}

func UACProblems(s UACSettings, administrator bool) []string {
	if !administrator {
		return nil
	}
	var problems []string
	if s.EnableLUASet && s.EnableLUA == 0 {
		problems = append(problems, "User Account Control is off (EnableLUA is 0): a program can become administrator without asking")
	}
	if s.ConsentAdminSet && s.ConsentAdmin == 0 {
		problems = append(problems, "User Account Control elevates without asking (ConsentPromptBehaviorAdmin is 0)")
	}
	return problems
}
