//go:build !linux

package preflight

// Options say what to check.
type Options struct {
	Firecracker, FirecrackerSHA256 string
	Jailer, JailerSHA256           string
	Kernel, KernelSHA256           string
	Rootfs, RootfsSHA256           string
	BootArgs                       string
	CgroupRoot                     string
	SlotDir                        string
	SkipVM                         bool
	Jailed                         bool
	JailUID, JailGID               int
	Services                       func(r *Report)
}

// Host is Linux-only.
func Host(o Options) Report {
	r := Report{Verdict: "FAIL"}
	r.add("platform", Fail, "preflight runs on Linux only")
	return r
}
