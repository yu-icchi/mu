package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/terraform"
)

func TestApp_tfStateRm(t *testing.T) {
	t.Parallel()
	removed := &terraform.StateRmOutput{Result: "Removed"}
	failed := &terraform.StateRmOutput{Result: "Error: Invalid target address", HasError: true}
	tests := []struct {
		name      string
		outputs   map[string]*terraform.StateRmOutput
		expectErr string
	}{
		{
			name:    "every address is removed",
			outputs: map[string]*terraform.StateRmOutput{"test_file.a": removed, "test_file.b": removed},
		},
		{
			// The other addresses are still removed, and the comment shows the result of each.
			name:      "an address fails",
			outputs:   map[string]*terraform.StateRmOutput{"test_file.a": failed, "test_file.b": removed},
			expectErr: "state rm failed: test_file.a",
		},
		{
			name:      "every address fails",
			outputs:   map[string]*terraform.StateRmOutput{"test_file.a": failed, "test_file.b": failed},
			expectErr: "state rm failed: test_file.a, test_file.b",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			app, m := newTestAppAndMock(gomock.NewController(t))
			m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{Number: 1}, nil)
			m.terraform.EXPECT().Setup(ctx).Return(nil)
			m.terraform.EXPECT().CompareVersion(ctx, "").Return(nil)
			m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).Return(&terraform.Output{}, nil)
			m.terraform.EXPECT().SwitchWorkspace(ctx, "").Return(nil)
			addresses := []string{"test_file.a", "test_file.b"}
			var comment string
			for _, address := range addresses {
				out := tt.outputs[address]
				m.terraform.EXPECT().StateRm(ctx, &terraform.StateRmParams{Address: address}, gomock.Any()).Return(out, nil)
				if comment != "" {
					comment += "\n"
				}
				comment += "### " + address + "\n```\n" + out.Result + "\n```\n"
			}
			m.github.EXPECT().CreateIssueComment(ctx, 1, comment).Return(nil)

			err := app.tfStateRm(ctx, 1, &config.Project{Name: "test"}, &command.StateRm{Addresses: addresses})
			if tt.expectErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, errStateRmFailed)
			require.EqualError(t, err, tt.expectErr)
		})
	}
}
