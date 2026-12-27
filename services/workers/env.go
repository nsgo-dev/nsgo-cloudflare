package workers

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
)

// Variable is a text a script finds in its env by Name.
type Variable struct {
	Name, Value string
	// Secret makes it one that nobody can read back. ParseEnv says so of all.
	Secret bool
}

// EnvError is a line of a .env file that ParseEnv cannot read. It does not hold the line, which may have a secret.
type EnvError struct{ Line int }

func (e *EnvError) Error() string { return fmt.Sprintf("line %d is not NAME=value", e.Line) }

var envName = regexp.MustCompile(`^[\w.-]+$`)

// ParseEnv reads the text of a .env file by the rules of dotenv, which Wrangler uses: NAME=value, with "export" before it or not, a value in quotes to hold spaces, "#" or several lines, and \n for a line break in double quotes alone. A "$" stands for itself. Of a name that is there twice the later value counts. What is no such line fails with an *EnvError rather than being left out.
func ParseEnv(text string) ([]Variable, error) {
	var all []Variable
	lines := strings.Split(strings.NewReplacer("\ufeff", "", "\r\n", "\n", "\r", "\n").Replace(text), "\n")
	for i := 0; i < len(lines); i++ {
		at := i + 1
		line := strings.TrimSpace(lines[i])
		if line == "" || line[0] == '#' {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if rest, export := strings.CutPrefix(name, "export "); export {
			name = strings.TrimSpace(rest)
		}
		if !ok || !envName.MatchString(name) {
			return nil, &EnvError{at}
		}
		value = strings.TrimSpace(value)
		if value != "" && strings.ContainsRune("\"'`", rune(value[0])) {
			quote := value[:1]
			// The rest of the first line as it is, since it may go on in the next.
			_, value, _ = strings.Cut(lines[i], "=")
			value = strings.TrimLeft(value, " \t")[1:]
			end := closing(value, quote)
			if whole := strings.TrimSpace(value); end < 0 && strings.HasSuffix(whole, quote) {
				// The backslash is the value's own, as at the end of a Windows path.
				end = strings.LastIndex(value, quote)
			}
			for end < 0 && i+1 < len(lines) {
				i++
				value += "\n" + lines[i]
				end = closing(value, quote)
			}
			if end < 0 {
				return nil, &EnvError{at}
			}
			if after := strings.TrimSpace(value[end+1:]); after != "" && after[0] != '#' {
				return nil, &EnvError{at}
			}
			if value = value[:end]; quote == `"` {
				value = strings.NewReplacer(`\n`, "\n", `\r`, "\r").Replace(value)
			}
		} else {
			value, _, _ = strings.Cut(value, "#")
			value = strings.TrimSpace(value)
		}
		all = slices.DeleteFunc(all, func(v Variable) bool { return v.Name == name })
		all = append(all, Variable{Name: name, Value: value, Secret: true})
	}
	return all, nil
}

// closing is where the quote ends that s is in, -1 for nowhere. One behind a backslash does not end it.
func closing(s, quote string) int {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++
		} else if s[i] == quote[0] {
			return i
		}
	}
	return -1
}

// maxBulk is how many secrets Cloudflare takes in a request of secrets alone.
const maxBulk = 100

// SetVariables adds many variables and secrets or replaces their values, and deploys the script with them once. What else it is bound to stays. It fails with ErrSecretExists for a variable that would replace a secret, whose value nobody could read back, and with ErrBindingExists for a name that belongs to something else than a text, such as a database.
func (c *Client) SetVariables(ctx context.Context, accountID, script string, all []Variable) error {
	if len(all) == 0 {
		return nil
	}
	now, err := c.bound(ctx, accountID, script)
	if err != nil {
		return err
	}
	// Secrets alone have a request of their own, which leaves the bindings out of it. It cannot make a secret of a variable, nor take more than so many: two requests could leave the script with half of them.
	bulk := len(all) <= maxBulk
	var kept []Binding
	for _, had := range now {
		i := slices.IndexFunc(all, func(v Variable) bool { return v.Name == had.Name })
		if i < 0 {
			kept = append(kept, had)
			continue
		}
		switch had.Type {
		case "secret_text":
			if !all[i].Secret {
				return fmt.Errorf("%s: %w", had.Name, ErrSecretExists)
			}
		case "plain_text", "json":
			bulk = false
		default:
			return fmt.Errorf("%s: %w", had.Name, ErrBindingExists)
		}
	}
	var set []map[string]any
	for _, v := range all {
		typ := "plain_text"
		if v.Secret {
			typ = "secret_text"
		} else {
			bulk = false
		}
		set = append(set, map[string]any{"name": v.Name, "type": typ, "text": v.Value})
	}
	if !bulk {
		_, err := c.revise(ctx, accountID, script, map[string]any{}, kept, set...)
		return err
	}
	secrets := map[string]cfworkers.ScriptSecretBulkUpdateParamsSecretsUnion{}
	for _, v := range all {
		text := cfworkers.ScriptSecretBulkUpdateParamsSecretsWorkersBindingKindSecretText{Name: sdk.String(v.Name), Text: sdk.String(v.Value)}
		text.Type.Value, text.Type.Present = cfworkers.ScriptSecretBulkUpdateParamsSecretsWorkersBindingKindSecretTextTypeSecretText, true
		secrets[v.Name] = text
	}
	params := cfworkers.ScriptSecretBulkUpdateParams{AccountID: sdk.String(accountID)}
	params.Secrets.Value, params.Secrets.Present = secrets, true
	_, err = c.scripts.Secrets.BulkUpdate(ctx, script, params)
	return err
}
