package app

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/terraform"
)

func Test_splitMessages(t *testing.T) {
	body := ":white_check_mark: **Plan Result**\nproject: `aws` dir: `test/aws` workspace: `default`\n\n```\nPlan: 1 to add, 0 to change, 0 to destroy.\n```\n\n\n<details><summary>Show Output</summary>\n\n```diff\n\n  # aws_s3_bucket.test_s3 will be created\n+   resource \"aws_s3_bucket\" \"test_s3\" {\n+       acceleration_status         = (known after apply)\n+       acl                         = (known after apply)\n+       arn                         = (known after apply)\n+       bucket                      = \"test-mu-bucket-dev\"\n+       bucket_domain_name          = (known after apply)\n+       bucket_prefix               = (known after apply)\n+       bucket_regional_domain_name = (known after apply)\n+       force_destroy               = false\n+       hosted_zone_id              = (known after apply)\n+       id                          = (known after apply)\n+       object_lock_enabled         = (known after apply)\n+       policy                      = (known after apply)\n+       region                      = (known after apply)\n+       request_payer               = (known after apply)\n+       tags                        = {\n+           \"Environment\" = \"dev\"\n+           \"Name\"        = \"dev bucket\"\n        }\n+       tags_all                    = {\n+           \"Environment\" = \"dev\"\n+           \"Name\"        = \"dev bucket\"\n        }\n+       website_domain              = (known after apply)\n+       website_endpoint            = (known after apply)\n    }\n\nPlan: 1 to add, 0 to change, 0 to destroy.\n\nWarning: AWS account ID not found for provider\n\n  with provider[\"registry.terraform.io/hashicorp/aws\"],\n  on main.tf line 6, in provider \"aws\":\n   6: provider \"aws\" {\n\nSee\nhttps://registry.terraform.io/providers/hashicorp/aws/latest/docs#skip_requesting_account_id\nfor implications.\n\n```\n</details>\n\n**next step**\n- To apply this plan, comment:\n  ```\n  mu apply -p aws\n  ```\n- To delete this plan and lock, comment:\n  ```\n  mu unlock -p aws\n  ```\n- To plan this project again, comment:\n  ```\n  mu plan -p aws\n  ```\n> [!WARNING]\n> Warning: AWS account ID not found for provider\n> \n>   with provider[\"registry.terraform.io/hashicorp/aws\"],\n>   on main.tf line 6, in provider \"aws\":\n>    6: provider \"aws\" {\n> \n> See\n> https://registry.terraform.io/providers/hashicorp/aws/latest/docs#skip_requesting_account_id\n> for implications.\n\n\n"
	app := &App{}
	// It fits in one comment, so it is left as it is.
	require.Equal(t, []string{body}, app.splitMessages(body))
}

// requireComments requires that each of msgs is a comment that GitHub accepts and shows properly.
func requireComments(t *testing.T, msgs []string) {
	t.Helper()
	for i, msg := range msgs {
		require.LessOrEqual(t, len(msg), github.MaxCommentLen, "comment %d", i)
		require.True(t, utf8.ValidString(msg), "comment %d cuts a character in two", i)
		require.Equal(t, strings.Count(msg, "<details>"), strings.Count(msg, "</details>"), "comment %d", i)
		var fences int
		for line := range textLines(msg) {
			if isFence(line) {
				fences++
			}
		}
		require.Zero(t, fences%2, "comment %d leaves a code block open", i)
	}
}

func TestApp_splitMessages_longLine(t *testing.T) {
	t.Parallel()
	app := &App{}
	cfg := &config.Project{Name: "test", Dir: "test", Workspace: "default"}
	tests := []struct {
		name string
		// value is a value in the plan that Terraform prints in one line.
		value string
		// char is a character that value is made of.
		char string
	}{
		{name: "longer than bufio.Scanner reads", value: strings.Repeat("A", 70_000), char: "A"},
		{name: "longer than several comments", value: strings.Repeat("A", 200_000), char: "A"},
		{name: "characters of several bytes", value: strings.Repeat("あ", 70_000), char: "あ"},
		{name: "``` in the value", value: "```" + strings.Repeat("A", 70_000) + "```", char: "A"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			comment := app.planSucceededMessage(cfg, &terraform.Output{
				Result: "Plan: 1 to add, 0 to change, 1 to destroy.",
				ChangedResult: "  # test_file.a will be created\n" +
					"  + content = \"" + tt.value + "\"\n" +
					"  # test_db.production will be destroyed\n",
			})
			msgs := app.splitMessages(comment)
			requireComments(t, msgs)

			all := strings.Join(msgs, "")
			assert.Equal(t, strings.Count(tt.value, tt.char), strings.Count(all, tt.char), "a part of the value is missing")
			assert.Contains(t, all, "# test_db.production will be destroyed")
			assert.Contains(t, msgs[len(msgs)-1], "mu apply -p test")
		})
	}
}

func TestApp_formatMarkdownAlert_longLine(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 70_000)
	assert.Equal(t, "> [!CAUTION]\n> "+long+"\n> Error: last line\n",
		(&App{}).formatMarkdownAlert("CAUTION", long+"\r\nError: last line"))
}

func TestSplitLine(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		line   string
		expect []string
	}{
		{name: "empty", line: "", expect: []string{""}},
		{name: "fits", line: "abcd", expect: []string{"abcd"}},
		{name: "longer", line: "abcdefghi", expect: []string{"abcd", "efgh", "i"}},
		{name: "a character on the boundary", line: "abあい", expect: []string{"ab", "あ", "い"}},
		{name: "not UTF-8", line: "\x80\x80\x80\x80\x80", expect: []string{"\x80\x80\x80\x80", "\x80"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expect, splitLine(tt.line, 4))
		})
	}
}

func TestApp_helpMessage(t *testing.T) {
	app := &App{}
	msg := app.helpMessage()
	fmt.Println(msg)
}
