//go:build !windows

package collector

import "context"

// queryChannelEnabled на не-Windows: журнал PrintService недоступен.
func queryChannelEnabled(string) (bool, error) {
	return false, errEventLogUnsupported
}

// requestChannelEnable на не-Windows: включение журнала не поддерживается.
func requestChannelEnable(context.Context, string) error {
	return errEventLogUnsupported
}
