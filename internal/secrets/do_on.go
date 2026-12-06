//go:build goexperiment.runtimesecret

package secrets

import "runtime/secret"

const ExperimentalWipe = true

func Do(f func()) { secret.Do(f) }
