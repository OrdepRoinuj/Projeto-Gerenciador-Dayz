//go:build !windows

package steamcmd

type procJob struct{}

func attachProcessJob(int) (*procJob, error) { return nil, nil }
func (*procJob) Terminate()                  {}
func (*procJob) Close()                      {}
