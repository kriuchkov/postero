package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/go-faster/errors"
	"github.com/spf13/cobra"

	appcore "github.com/kriuchkov/postero/internal/app"
	"github.com/kriuchkov/postero/internal/core/models"
)

var (
	rulesMailbox string
	rulesAccount string
	rulesYes     bool
)

var rulesCmd = &cobra.Command{
	Use:   "rules",
	Short: "Show the filing rules from the config",
	Long: `Rules file newly synced mail as it arrives (see "rules:" in the config).
"pstr rules" lists them; "pstr rules apply" runs them over mail that is
already here.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := appcore.LoadConfig()
		if err != nil {
			return err
		}
		renderRules(cmd.OutOrStdout(), appcore.RulesFromConfig(cfg))
		return nil
	},
}

var rulesApplyCmd = &cobra.Command{
	Use:   "apply",
	Short: "Run the filing rules over mail already in a mailbox",
	Long: `Apply runs the configured rules over the stored mail of a mailbox (the
inbox by default) and prints what they change. Without --yes nothing is
saved: the report says what would change. Trashed mail is never touched.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		_, store, cfg, err := appcore.NewMessageServiceWithStore()
		if err != nil {
			return err
		}
		rules := appcore.RulesFromConfig(cfg)
		if len(rules) == 0 {
			return errors.New(`no rules configured (add a "rules:" section to the config)`)
		}
		box, ok := models.ParseMailbox(rulesMailbox)
		if !ok {
			return errors.Errorf("unknown mailbox %q", rulesMailbox)
		}
		account := ""
		if strings.TrimSpace(rulesAccount) != "" {
			resolved, found := appcore.ResolveAccount(cfg, rulesAccount)
			if !found {
				return errors.Errorf("unknown account %q", rulesAccount)
			}
			account = resolved.Name
		}
		report, err := appcore.NewRuleApplier(store).ApplyRules(commandContext(), rules, box.Criteria(account), !rulesYes)
		if err != nil {
			return err
		}
		renderRuleReport(cmd.OutOrStdout(), report, !rulesYes)
		return nil
	},
}

func renderRules(out io.Writer, rules []models.MailRule) {
	if len(rules) == 0 {
		fmt.Fprintln(out, `No rules configured. Add a "rules:" section to the config.`)
		return
	}
	for _, rule := range rules {
		var when, then []string
		for _, pair := range [][2]string{{"from", rule.From}, {"to", rule.To}, {"subject", rule.Subject}, {"account", rule.Account}} {
			if pair[1] != "" {
				when = append(when, fmt.Sprintf("%s contains %q", pair[0], pair[1]))
			}
		}
		if rule.ListOnly {
			when = append(when, "a mailing list")
		}
		if rule.Label != "" {
			then = append(then, "label "+rule.Label)
		}
		for _, action := range []struct {
			on   bool
			name string
		}{{rule.Archive, "archive"}, {rule.MarkRead, "mark read"}, {rule.Spam, "spam"}, {rule.Star, "star"}} {
			if action.on {
				then = append(then, action.name)
			}
		}
		if len(when) == 0 {
			when = []string{"(no conditions: matches nothing)"}
		}
		fmt.Fprintf(out, "%s: when %s → %s\n", fallbackText(rule.Name, "(unnamed)"), strings.Join(when, " and "), strings.Join(then, ", "))
	}
}

func renderRuleReport(out io.Writer, report models.RuleReport, dryRun bool) {
	verb := "Changed"
	if dryRun {
		verb = "Would change"
	}
	fmt.Fprintf(out, "%s %d of %d messages.\n", verb, report.Changed, report.Considered)
	names := make([]string, 0, len(report.ByRule))
	for name := range report.ByRule {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		fmt.Fprintf(out, "  %s: %d", fallbackText(name, "(unnamed)"), report.ByRule[name])
		if examples := report.Examples[name]; len(examples) > 0 {
			fmt.Fprintf(out, " — e.g. %s", strings.Join(quoteAll(examples), ", "))
		}
		fmt.Fprintln(out)
	}
	if dryRun && report.Changed > 0 {
		fmt.Fprintln(out, "Nothing was saved. Run again with --yes to apply.")
	}
}

func quoteAll(values []string) []string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = fmt.Sprintf("%q", value)
	}
	return quoted
}

func init() {
	rulesApplyCmd.Flags().StringVar(&rulesMailbox, "mailbox", "inbox", "mailbox to run the rules over")
	rulesApplyCmd.Flags().StringVar(&rulesAccount, "account", "", "limit to one account (name or email)")
	rulesApplyCmd.Flags().BoolVar(&rulesYes, "yes", false, "save the changes instead of only reporting them")
	rulesCmd.AddCommand(rulesApplyCmd)
	rootCmd.AddCommand(rulesCmd)
}
