package mask

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testGetenv(env map[string]string) func(string) string {
	return func(name string) string {
		return env[name]
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	env := testGetenv(map[string]string{
		"SECRET":       "s3cr3t",
		"LONG_SECRET":  "s3cr3t-and-more",
		"SAME_SECRET":  "s3cr3t",
		"EMPTY_SECRET": "",
	})
	tests := []struct {
		name          string
		spec          string
		sep           string
		values        []string
		patterns      int
		emptyEnvs     []string
		expectNil     bool
		expectErrPart string
	}{
		{name: "empty", spec: "", expectNil: true},
		{name: "only separators and spaces", spec: " , ,\n", expectNil: true},
		{
			name:   "env and regexp",
			spec:   "env:SECRET,regexp:AKIA[0-9A-Z]{16}",
			values: []string{"s3cr3t"},
			// One pattern.
			patterns: 1,
		},
		{
			name:     "a list over several lines",
			spec:     "env:SECRET,\n  regexp:token-[a-z]+,\n",
			values:   []string{"s3cr3t"},
			patterns: 1,
		},
		{
			name:     "another separator for patterns with commas",
			spec:     "env:SECRET;regexp:a{1,3}b",
			sep:      ";",
			values:   []string{"s3cr3t"},
			patterns: 1,
		},
		{
			name:   "longer values first, duplicates once",
			spec:   "env:SECRET,env:LONG_SECRET,env:SAME_SECRET",
			values: []string{"s3cr3t-and-more", "s3cr3t"},
		},
		{
			name:      "empty and unset environment variables mask nothing",
			spec:      "env:EMPTY_SECRET,env:UNSET_SECRET",
			emptyEnvs: []string{"EMPTY_SECRET", "UNSET_SECRET"},
		},
		{name: "no type", spec: "SECRET", expectErrPart: "want env:NAME or regexp:EXPR"},
		{name: "unknown type", spec: "value:s3cr3t", expectErrPart: `unknown type "value"`},
		{name: "no variable name", spec: "env:", expectErrPart: "name is empty"},
		{name: "invalid regexp", spec: "regexp:(", expectErrPart: "missing closing )"},
		{name: "regexp matching the empty string", spec: "regexp:a*", expectErrPart: "matches the empty string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m, err := Parse(tt.spec, tt.sep, env)
			if tt.expectErrPart != "" {
				require.ErrorIs(t, err, errInvalidMask)
				assert.ErrorContains(t, err, tt.expectErrPart)
				return
			}
			require.NoError(t, err)
			if tt.expectNil {
				assert.Nil(t, m)
				return
			}
			require.NotNil(t, m)
			assert.Equal(t, tt.values, m.values)
			assert.Len(t, m.patterns, tt.patterns)
			assert.Equal(t, tt.emptyEnvs, m.EmptyEnvs())
		})
	}
}

func newTestMasker(t *testing.T, spec string) *Masker {
	t.Helper()
	m, err := Parse(spec, "", testGetenv(map[string]string{
		"PASSWORD":      "p@ss",
		"LONG_PASSWORD": "p@ss-word",
	}))
	require.NoError(t, err)
	return m
}

func TestMasker_Mask(t *testing.T) {
	t.Parallel()
	m := newTestMasker(t, "env:PASSWORD,env:LONG_PASSWORD,regexp:AKIA[0-9A-Z]{16}")

	in := `+ password = "p@ss"
+ admin_password = "p@ss-word"
+ access_key = "AKIAABCDEFGHIJKLMNOP"
+ name = "app"`
	expect := `+ password = "***"
+ admin_password = "***"
+ access_key = "***"
+ name = "app"`
	assert.Equal(t, expect, m.Mask(in))

	// Replacement characters in values are taken literally.
	dollar, err := Parse("regexp:secret", "", testGetenv(nil))
	require.NoError(t, err)
	assert.Equal(t, "$1 ***", dollar.Mask("$1 secret"))

	var nilMasker *Masker
	assert.Equal(t, in, nilMasker.Mask(in))
}

func TestMasker_MaskError(t *testing.T) {
	t.Parallel()
	m := newTestMasker(t, "env:PASSWORD")
	base := errors.New("exit status 1")
	err := fmt.Errorf("terraform plan: invalid password p@ss: %w", base)

	masked := m.MaskError(err)
	assert.EqualError(t, masked, "terraform plan: invalid password ***: exit status 1")
	require.ErrorIs(t, masked, base)

	clean := errors.New("nothing to mask")
	assert.Same(t, clean, m.MaskError(clean))
	require.NoError(t, m.MaskError(nil))
	var nilMasker *Masker
	assert.Same(t, err, nilMasker.MaskError(err))
}

func TestMasker_Writer(t *testing.T) {
	t.Parallel()
	m := newTestMasker(t, "env:PASSWORD,regexp:AKIA[0-9A-Z]{16}")

	t.Run("a value split over writes is masked", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		w := m.Writer(&out)
		for _, chunk := range []string{"password = p@", "ss\nkey = AKIAABCDEF", "GHIJKLMNOP\nlast line p@ss"} {
			n, err := w.Write([]byte(chunk))
			require.NoError(t, err)
			assert.Equal(t, len(chunk), n)
		}
		// Only whole lines are written before Close.
		assert.Equal(t, "password = ***\nkey = ***\n", out.String())
		require.NoError(t, w.Close())
		assert.Equal(t, "password = ***\nkey = ***\nlast line ***", out.String())
	})

	t.Run("a long line without newline is written", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		w := m.Writer(&out)
		long := strings.Repeat("x", maxBufferedLine) + "p@ss"
		_, err := w.Write([]byte(long))
		require.NoError(t, err)
		assert.Equal(t, strings.Repeat("x", maxBufferedLine)+"***", out.String())
	})

	t.Run("concurrent writes", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		w := m.Writer(&out)
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				for range 100 {
					_, _ = w.Write([]byte("p@ss\n"))
				}
			})
		}
		wg.Wait()
		require.NoError(t, w.Close())
		assert.Equal(t, strings.Repeat("***\n", 1000), out.String())
	})
}
