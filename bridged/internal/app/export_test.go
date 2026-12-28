package app

import "time"

// SetReconnectAfter shortens the looks at the logins after a move, for a test (before StartBridges).
func SetReconnectAfter(d ...time.Duration) (restore func()) {
	old := reconnectAfter
	reconnectAfter = d
	return func() { reconnectAfter = old }
}
