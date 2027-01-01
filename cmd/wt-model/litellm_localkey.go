// `wt-model litellm local-key` — make and check the local key: a second
// LiteLLM key under which the proxy stores no prompts. No command prints it.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/litellm"
	"github.com/spf13/cobra"
)

// localKeyCmd is `wt-model litellm local-key`.
func localKeyCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "local-key",
		Short: "Make and check the local key, a LiteLLM key under which no prompts are stored",
	}
	var replace bool
	createC := &cobra.Command{
		Use:   "create",
		Short: "Create the local key, check it and store it (the key is never printed)",
		Long: `Create a second LiteLLM key, named wt-model-local, whose metadata tells the
proxy to store no prompts in its spend log. The proxy pair's key creates it.
It is checked, then written mode 0600 to the file local_key_file names in the
[litellm] table of ~/.config/wt-model/config.toml (litellm-local.key beside it
by default). Only that file's path is printed, never the key.

A key already stored is refused. The proxy keeps key names unique, so a key
named wt-model-local that the proxy still has is refused too.

Flags:
  --replace   delete the proxy's wt-model-local key first, then create a new
              one; if that fails, the old key stays deleted

Exit codes:
  0  done
  1  any failure`,
		Example: `  wt-model litellm local-key create
  wt-model litellm local-key create --replace`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLocalKeyCreate(cmd.Context(), cmd.OutOrStdout(), replace)
		},
	}
	createC.Flags().BoolVar(&replace, "replace", false, "delete the proxy's wt-model-local key, then create a new one")
	statusC := &cobra.Command{
		Use:   "status",
		Short: "Check that the stored local key is live and stores no prompts",
		Long: `Ask the proxy about the stored local key. It passes only when the proxy knows
the key, its metadata sets store_prompts_in_spend_logs to false, and it is not
blocked, expired or deleted. The key is never printed.

Exit codes:
  0  the key passes
  1  it does not, there is no key, or the check could not be made`,
		Example:      `  wt-model litellm local-key status`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLocalKeyStatus(cmd.Context(), cmd.OutOrStdout())
		},
	}
	c.AddCommand(createC, statusC)
	return c
}

// localKeyAdmin is the model-API client of the proxy pair, required here.
func localKeyAdmin() (*litellm.AdminClient, error) {
	pair, err := config.ResolveProxy()
	if err != nil {
		return nil, config.ConfigError(err)
	}
	admin := litellm.AdminFromPair(pair.URL, pair.APIKey)
	if admin == nil {
		return nil, errors.New("the LiteLLM proxy url and key are not both set — run 'wt-model litellm set --url URL --api-key KEY'")
	}
	return admin, nil
}

// runLocalKeyCreate creates, checks and stores the local key, in that order,
// so nothing is stored that did not pass. replace deletes the proxy's old key
// first (its names are unique) and overwrites a file that cannot be read.
func runLocalKeyCreate(ctx context.Context, out io.Writer, replace bool) error {
	admin, err := localKeyAdmin()
	if err != nil {
		return err
	}
	path, err := config.LocalProxyKeyPath()
	if err != nil {
		return err
	}
	if !replace {
		key, err := config.LocalProxyKey()
		if err != nil {
			return err
		}
		if key != "" {
			return fmt.Errorf("a local key is already stored in %s — replace it with 'wt-model litellm local-key create --replace'", path)
		}
	} else if err := admin.DeleteLocalKey(ctx); err != nil {
		return err
	}
	key, err := admin.CreateLocalKey(ctx)
	if err == nil {
		err = admin.CheckLocalKey(ctx, key)
	}
	if err == nil {
		err = config.SetLocalProxyKey(key)
	}
	if err != nil {
		return fmt.Errorf("no local key was stored: %w — when fixed, run 'wt-model litellm local-key create --replace'", err)
	}
	fmt.Fprintln(out, path)
	return nil
}

// checkedLocalKey loads the stored local key and checks it with the proxy
// through admin. The key is "" on every error.
func checkedLocalKey(ctx context.Context, admin *litellm.AdminClient) (string, error) {
	key, err := config.LocalProxyKey()
	if err != nil {
		return "", err
	}
	if key == "" {
		return "", errors.New("there is no local key — run 'wt-model litellm local-key create'")
	}
	if err := admin.CheckLocalKey(ctx, key); err != nil {
		return "", err
	}
	return key, nil
}

// runLocalKeyStatus checks the stored local key against the proxy.
func runLocalKeyStatus(ctx context.Context, out io.Writer) error {
	admin, err := localKeyAdmin()
	if err != nil {
		return err
	}
	if _, err := checkedLocalKey(ctx, admin); err != nil {
		return err
	}
	path, err := config.LocalProxyKeyPath()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "local key: ok, no prompts are stored (%s)\n", path)
	return nil
}
