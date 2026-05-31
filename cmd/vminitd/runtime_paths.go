package main

const defaultVMExecPath = "/sbin/vmexec"

func processRuntimePaths(fullOCI, newContainer bool, requestedRuntime string) (ociRuntimePath, vmexecPath string) {
	if !fullOCI {
		return "", requestedRuntime
	}
	if newContainer && requestedRuntime != "" {
		return requestedRuntime, ""
	}
	return "", defaultVMExecPath
}
