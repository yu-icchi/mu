package app

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// invalidArtifactNameChars are the characters actions/upload-artifact rejects in artifact names.
// The paths of uploaded files reject the same characters except "/" and "\".
const invalidArtifactNameChars = "\":<>|*?\r\n\\/"

func TestApp_genArtifactName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		project      string
		workspace    string
		expect       string
		expectPlanFn string
	}{
		{
			name:         "plain name",
			project:      "test",
			workspace:    "default",
			expect:       "mu_test_default_1",
			expectPlanFn: "test_default_1.tfplan",
		},
		{
			name:         "empty workspace",
			project:      "test",
			workspace:    "",
			expect:       "mu_test__1",
			expectPlanFn: "test__1.tfplan",
		},
		{
			name:         "slash in the project name",
			project:      "aws/prod",
			workspace:    "default",
			expect:       "mu_aws%2Fprod_default_1",
			expectPlanFn: "aws%2Fprod_default_1.tfplan",
		},
		{
			name:         "slash in the workspace",
			project:      "test",
			workspace:    "team/a",
			expect:       "mu_test_team%2Fa_1",
			expectPlanFn: "test_team%2Fa_1.tfplan",
		},
		{
			name:         "every rejected character",
			project:      "a\":<>|*?\r\n\\/b",
			workspace:    "default",
			expect:       "mu_a%22%3A%3C%3E%7C%2A%3F%0D%0A%5C%2Fb_default_1",
			expectPlanFn: "a%22%3A%3C%3E%7C%2A%3F%0D%0A%5C%2Fb_default_1.tfplan",
		},
		{
			name:         "percent sign is escaped so that names stay distinct",
			project:      "a%2Fb",
			workspace:    "default",
			expect:       "mu_a%252Fb_default_1",
			expectPlanFn: "a%252Fb_default_1.tfplan",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app := &App{}
			artifactName := app.genArtifactName(tt.project, tt.workspace, 1)
			planFilename := app.genPlanFilename(tt.project, tt.workspace, 1)
			assert.Equal(t, tt.expect, artifactName)
			assert.Equal(t, tt.expectPlanFn, planFilename)
			assert.False(t, strings.ContainsAny(artifactName, invalidArtifactNameChars), artifactName)
			assert.False(t, strings.ContainsAny(planFilename, invalidArtifactNameChars), planFilename)
		})
	}

	t.Run("a/b and a%2Fb do not share an artifact", func(t *testing.T) {
		t.Parallel()
		app := &App{}
		assert.NotEqual(t, app.genArtifactName("a/b", "default", 1), app.genArtifactName("a%2Fb", "default", 1))
	})
}
