//go:build !darwin

package downstream

import "os/exec"

// No unconfined fallback on a platform without the Mac policy.
func confined(Service, string, wechatEnv) (*exec.Cmd, error) { return nil, errDenied }
func wechatAudit() (string, error)                           { return "", errDenied }
