//go:build !unix

package vault

func trustedProvider(string) bool { return false }
