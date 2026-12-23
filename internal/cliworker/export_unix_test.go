//go:build unix

package cliworker

func SetSignInUIDForTest(uid int) func() {
	old := signInUID
	signInUID = func() int { return uid }
	return func() { signInUID = old }
}
