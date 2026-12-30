package artifact

import (
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type uploadArtifactWithOptions struct {
	Name          string `yaml:"name,omitempty"`
	Path          string `yaml:"path,omitempty"`
	Overwrite     bool   `yaml:"overwrite,omitempty"`
	RetentionDays int    `yaml:"retention-days,omitempty"`
}

func (u *uploadArtifactWithOptions) withType() string {
	return "upload_artifact"
}

type UploadArtifactParams struct {
	Version   string
	Dir       string
	Artifacts []*Artifact
	// RetentionDays is the number of days to keep the artifacts. 0 keeps them for the
	// repository's artifact retention period.
	RetentionDays int
}

type Artifact struct {
	Name string
	// Paths are the files in the artifact. They have to be in the same directory: actions/upload-artifact
	// keeps the paths below the closest directory that they have in common.
	Paths     []string
	Overwrite bool
}

func UploadArtifacts(params *UploadArtifactParams) error {
	const (
		using      = "composite"
		uses       = "actions/upload-artifact@"
		actionFile = "action.yaml"
	)
	steps := make([]Setup, 0, len(params.Artifacts))
	for _, artifact := range params.Artifacts {
		step := Setup{
			Name: artifact.Name,
			Uses: uses + params.Version,
			With: &uploadArtifactWithOptions{
				Name:          artifact.Name,
				Path:          strings.Join(artifact.Paths, "\n"),
				Overwrite:     artifact.Overwrite,
				RetentionDays: params.RetentionDays,
			},
		}
		steps = append(steps, step)
	}
	action := &Action{
		Runs: Runs{
			Using: using,
			Steps: steps,
		},
	}
	if fd, err := os.Stat(params.Dir); os.IsNotExist(err) || !fd.IsDir() {
		if err := os.Mkdir(params.Dir, 0755); err != nil {
			return err
		}
	}
	file, err := os.Create(filepath.Join(params.Dir, actionFile))
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
	}()
	encoder := yaml.NewEncoder(file)
	encoder.SetIndent(2)
	if err := encoder.Encode(action); err != nil {
		return err
	}
	return encoder.Close()
}
