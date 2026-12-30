package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/runcoil/runcoil/internal/configtest"
)

func TestValidateNamesTheSection(t *testing.T) {
	cfg := configtest.Defaults[Config](t)
	assert.NoError(t, cfg.Validate())

	cfg.UI.Port = 0
	assert.EqualError(t, cfg.Validate(), "ui: port must be between 1 and 65535")
}

func TestExamplesHoldTheDefaults(t *testing.T) {
	configtest.CheckExamples[Config](t)
}
