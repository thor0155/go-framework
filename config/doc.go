// Package config loads YAML configuration with viper, expanding ${ENV:default}
// placeholders, and holds the build information (app name, environment,
// version, commit) that is set at link time with -ldflags -X.
package config
