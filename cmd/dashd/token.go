package main

import (
	"context"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/tonym128/dashd/internal/money"
	"github.com/tonym128/dashd/internal/store"
)

// runToken issues, lists and revokes tokens in the database a server reads.
// Run it where that database is, for a container:
//
//	docker exec dashd-server dashd token create -role ingest -developer alice
func runToken(ctx context.Context, o options, st *store.Store, out io.Writer) error {
	switch o.sub {
	case "create":
		machine := ""
		if o.tokenRole == store.TokenRoleIngest && o.machineSet {
			machine = o.machine
		}
		tok, secret, err := st.CreateToken(o.tokenRole, o.developer, machine, o.tokenLabel)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s\n\n", secret)
		fmt.Fprintf(out, "Issued %s: role %s", tok.ID, tok.Role)
		if tok.Developer != "" {
			fmt.Fprintf(out, ", developer %s", tok.Developer)
		}
		if tok.Machine != "" {
			fmt.Fprintf(out, ", machine %s", tok.Machine)
		}
		fmt.Fprintln(out, ".")
		fmt.Fprintln(out, "This is the only time the token is shown; dashd keeps only its hash.")
		if tok.Role == store.TokenRoleIngest {
			fmt.Fprintln(out, "Give it to the push agent with -ingest-token-file.")
		}
		if tok.Role != store.TokenRoleIngest {
			counts, err := st.TokenCounts(ctx)
			if err == nil && counts[store.TokenRoleAdmin] == 0 && o.adminToken == "" && o.authToken == "" {
				fmt.Fprintln(out, "Note: the dashboard now needs a token. Issue an admin token too (-role admin) unless the server has -auth-token or -admin-token.")
			}
		}
		return nil
	case "list":
		toks, err := st.Tokens(ctx)
		if err != nil {
			return err
		}
		if len(toks) == 0 {
			fmt.Fprintln(out, "No tokens issued. Create one with: dashd token create -role ingest -developer <name>")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tROLE\tDEVELOPER\tMACHINE\tCREATED\tSTATE\tLABEL")
		for _, t := range toks {
			state := "live"
			if t.RevokedAt > 0 {
				state = "revoked " + time.Unix(t.RevokedAt, 0).Format("2006-01-02")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Role, dash(t.Developer), dash(t.Machine),
				time.Unix(t.CreatedAt, 0).Format("2006-01-02"), state, t.Label)
		}
		return tw.Flush()
	case "revoke":
		if o.tokenID == "" {
			return fmt.Errorf("token revoke needs -id (see dashd token list)")
		}
		ok, err := st.RevokeToken(o.tokenID)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no live token with id %q", o.tokenID)
		}
		fmt.Fprintf(out, "Revoked %s. A server stops accepting it within a few seconds.\n", o.tokenID)
		return nil
	}
	return fmt.Errorf("token needs one of: create, list, revoke")
}

// runDeveloper lists developers and sets whether one shares their usage.
// A developer can also choose for themselves on the dashboard's Team view.
func runDeveloper(ctx context.Context, o options, st *store.Store, out io.Writer) error {
	switch o.sub {
	case "list":
		devs, err := st.Developers(ctx)
		if err != nil {
			return err
		}
		if len(devs) == 0 {
			fmt.Fprintln(out, "No developers yet.")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "DEVELOPER\tUSAGE")
		for _, d := range devs {
			vis := "private"
			if d.Share {
				vis = "shared with the team"
			}
			fmt.Fprintf(tw, "%s\t%s\n", d.Name, vis)
		}
		return tw.Flush()
	case "share", "unshare":
		if o.developer == "" {
			return fmt.Errorf("developer %s needs -developer <name>", o.sub)
		}
		if err := st.SetSharing(o.developer, o.sub == "share"); err != nil {
			return err
		}
		if o.sub == "share" {
			fmt.Fprintf(out, "%s's usage is now shared with the team.\n", o.developer)
		} else {
			fmt.Fprintf(out, "%s's usage is now private: only they and admins see it.\n", o.developer)
		}
		return nil
	case "assign":
		// Usage pushed before anyone was named (the shared -ingest-token, or a
		// server without -default-developer) is nobody's until assigned.
		if o.developer == "" {
			return fmt.Errorf("developer assign needs -developer <name>")
		}
		calls, sessions, err := st.AssignDeveloper(o.developer)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Assigned %s calls in %s sessions that named no developer to %s.\n", money.Count(calls), money.Count(sessions), o.developer)
		return nil
	}
	return fmt.Errorf("developer needs one of: list, share, unshare, assign")
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
