package artifact

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUploadArtifact(t *testing.T) {
	t.Parallel()
	artifacts := []*Artifact{
		{
			Name:      "test-01",
			Paths:     []string{"dir/test-01.tfplan", "dir/test-01.tfplan.json"},
			Overwrite: true,
		},
		{
			Name:      "test-02",
			Paths:     []string{"test-02.tfplan"},
			Overwrite: true,
		},
	}
	tests := []struct {
		name          string
		retentionDays int
		expect        string
	}{
		{
			name:          "the repository's retention period",
			retentionDays: 0,
			expect: `runs:
  using: composite
  steps:
    - name: test-01
      uses: actions/upload-artifact@v4
      with:
        name: test-01
        path: |-
          dir/test-01.tfplan
          dir/test-01.tfplan.json
        overwrite: true
    - name: test-02
      uses: actions/upload-artifact@v4
      with:
        name: test-02
        path: test-02.tfplan
        overwrite: true
`,
		},
		{
			name:          "retention days",
			retentionDays: 7,
			expect: `runs:
  using: composite
  steps:
    - name: test-01
      uses: actions/upload-artifact@v4
      with:
        name: test-01
        path: |-
          dir/test-01.tfplan
          dir/test-01.tfplan.json
        overwrite: true
        retention-days: 7
    - name: test-02
      uses: actions/upload-artifact@v4
      with:
        name: test-02
        path: test-02.tfplan
        overwrite: true
        retention-days: 7
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// A directory that does not exist yet, as on the first run.
			dir := filepath.Join(t.TempDir(), "upload-artifact")
			err := UploadArtifacts(&UploadArtifactParams{
				Version:       "v4",
				Dir:           dir,
				Artifacts:     artifacts,
				RetentionDays: tt.retentionDays,
			})
			require.NoError(t, err)

			file, err := os.ReadFile(filepath.Join(dir, "action.yaml"))
			require.NoError(t, err)
			require.Equal(t, tt.expect, string(file))
		})
	}
}
