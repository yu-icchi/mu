package app

import (
	"context"

	"github.com/yu-icchi/mu/pkg/mask"
	"github.com/yu-icchi/mu/pkg/terraform"
)

// maskedTerraform masks sensitive values in everything Terraform outputs through mu:
//
//   - what a command streams to the job log,
//   - the output it returns, from which the pull request comments, the job summary and the
//     action outputs are made,
//   - its errors.
//
// It implements every method of terraform.Terraform itself instead of embedding it, so that a
// method added later does not bypass the masks unnoticed.
type maskedTerraform struct {
	tf     terraform.Terraform
	masker *mask.Masker
}

var _ terraform.Terraform = (*maskedTerraform)(nil)

func (t *maskedTerraform) Setup(ctx context.Context) error {
	return t.masker.MaskError(t.tf.Setup(ctx))
}

func (t *maskedTerraform) Version(ctx context.Context) (string, map[string]string, error) {
	version, providers, err := t.tf.Version(ctx)
	return version, providers, t.masker.MaskError(err)
}

func (t *maskedTerraform) CompareVersion(ctx context.Context, version string) error {
	return t.masker.MaskError(t.tf.CompareVersion(ctx, version))
}

func (t *maskedTerraform) Init(
	ctx context.Context, params *terraform.InitParams, opts ...terraform.Option,
) (*terraform.Output, error) {
	opts, closeStream := t.maskStream(opts)
	out, err := t.tf.Init(ctx, params, opts...)
	closeStream()
	return t.maskOutput(out), t.masker.MaskError(err)
}

func (t *maskedTerraform) SwitchWorkspace(ctx context.Context, workspace string) error {
	return t.masker.MaskError(t.tf.SwitchWorkspace(ctx, workspace))
}

func (t *maskedTerraform) Plan(
	ctx context.Context, params *terraform.PlanParams, opts ...terraform.Option,
) (*terraform.Output, error) {
	opts, closeStream := t.maskStream(opts)
	out, err := t.tf.Plan(ctx, params, opts...)
	closeStream()
	return t.maskOutput(out), t.masker.MaskError(err)
}

func (t *maskedTerraform) Apply(
	ctx context.Context, params *terraform.ApplyParams, opts ...terraform.Option,
) (*terraform.Output, error) {
	opts, closeStream := t.maskStream(opts)
	out, err := t.tf.Apply(ctx, params, opts...)
	closeStream()
	return t.maskOutput(out), t.masker.MaskError(err)
}

func (t *maskedTerraform) ForceUnlock(
	ctx context.Context, lockID string, opts ...terraform.Option,
) (*terraform.ForceUnlockOutput, error) {
	opts, closeStream := t.maskStream(opts)
	out, err := t.tf.ForceUnlock(ctx, lockID, opts...)
	closeStream()
	if out != nil {
		masked := *out
		masked.Result = t.masker.Mask(out.Result)
		masked.Error = t.masker.MaskError(out.Error)
		out = &masked
	}
	return out, t.masker.MaskError(err)
}

func (t *maskedTerraform) Import(
	ctx context.Context, params *terraform.ImportParams, opts ...terraform.Option,
) (*terraform.ImportOutput, error) {
	opts, closeStream := t.maskStream(opts)
	out, err := t.tf.Import(ctx, params, opts...)
	closeStream()
	if out != nil {
		masked := *out
		masked.Result = t.masker.Mask(out.Result)
		masked.Error = t.masker.MaskError(out.Error)
		out = &masked
	}
	return out, t.masker.MaskError(err)
}

func (t *maskedTerraform) StateRm(
	ctx context.Context, params *terraform.StateRmParams, opts ...terraform.Option,
) (*terraform.StateRmOutput, error) {
	opts, closeStream := t.maskStream(opts)
	out, err := t.tf.StateRm(ctx, params, opts...)
	closeStream()
	if out != nil {
		masked := *out
		masked.Result = t.masker.Mask(out.Result)
		masked.Error = t.masker.MaskError(out.Error)
		out = &masked
	}
	return out, t.masker.MaskError(err)
}

func (t *maskedTerraform) Cleanup(ctx context.Context) {
	t.tf.Cleanup(ctx)
}

// maskStream replaces the stream that opts set, if any, with one that masks what is written
// to it. Call the returned function when the command finishes, to write its last line.
func (t *maskedTerraform) maskStream(opts []terraform.Option) ([]terraform.Option, func()) {
	stream := terraform.StreamOf(opts...)
	if stream == nil {
		return opts, func() {}
	}
	w := t.masker.Writer(stream)
	// A later option wins, and the caller's slice is left as it is.
	opts = append(opts[:len(opts):len(opts)], terraform.WithStream(w))
	return opts, func() {
		_ = w.Close()
	}
}

func (t *maskedTerraform) maskOutput(out *terraform.Output) *terraform.Output {
	if out == nil {
		return nil
	}
	masked := *out
	masked.Result = t.masker.Mask(out.Result)
	masked.OutsideTerraform = t.masker.Mask(out.OutsideTerraform)
	masked.ChangedResult = t.masker.Mask(out.ChangedResult)
	masked.Warning = t.masker.Mask(out.Warning)
	masked.Error = t.masker.MaskError(out.Error)
	masked.RawLog = t.masker.Mask(out.RawLog)
	return &masked
}
