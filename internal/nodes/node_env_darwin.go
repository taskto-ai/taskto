package nodes

import "os"

const nodeSessionPath = "/usr/bin:/bin:/usr/sbin:/sbin"

func restrictNodeEnvironment() error {
	os.Clearenv()
	return os.Setenv("PATH", nodeSessionPath)
}
