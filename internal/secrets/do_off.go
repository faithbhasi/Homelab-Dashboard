//go:build !goexperiment.runtimesecret

package secrets

// ExperimentalWipe reports whether this binary was built with GOEXPERIMENT=runtimesecret.
const ExperimentalWipe = false

// Do runs f. In a build with runtime/secret it also erases temporaries used by f.
func Do(f func()) { f() }
