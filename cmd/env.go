/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"flag"
	"fmt"
	"strings"
)

// EnvPrefix starts the environment variable of every flag: --enable-writes is
// ALERT_OPERATOR_ENABLE_WRITES. OLM passes a Subscription's spec.config.env to the manager but
// no arguments, so under OLM this is how the flags are set (docs/olm.md).
const EnvPrefix = "ALERT_OPERATOR_"

// envSetting is a flag that took its value from the environment.
type envSetting struct {
	Flag, Env, Value string
}

// envName is the environment variable of a flag.
func envName(flagName string) string {
	return EnvPrefix + strings.ToUpper(strings.ReplaceAll(flagName, "-", "_"))
}

// flagsFromEnv sets every flag that was not given on the command line from its environment
// variable, if that is set. A flag on the command line wins over the environment.
func flagsFromEnv(fs *flag.FlagSet, lookup func(string) (string, bool)) ([]envSetting, error) {
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	var settings []envSetting
	var err error
	fs.VisitAll(func(f *flag.Flag) {
		if err != nil || given[f.Name] {
			return
		}
		env := envName(f.Name)
		v, ok := lookup(env)
		if !ok {
			return
		}
		if setErr := fs.Set(f.Name, v); setErr != nil {
			err = fmt.Errorf("%s=%q for --%s: %w", env, v, f.Name, setErr)
			return
		}
		settings = append(settings, envSetting{Flag: "--" + f.Name, Env: env, Value: v})
	})
	return settings, err
}
