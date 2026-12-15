package cli

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/dockerrunner"
	"github.com/owainlewis/machinist/internal/kuberunner"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/spf13/cobra"
)

func newKubernetesCommand(options *commandOptions) *cobra.Command {
	root := &cobra.Command{Use: "kubernetes", Short: "Manage the operator's Kubernetes runner"}
	root.AddCommand(&cobra.Command{Use: "install", Short: "Install the private gVisor runner namespace and restricted egress proxy", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := config.LoadRunner(options.configPath)
		if err != nil {
			return err
		}
		if cfg.Kubernetes == nil {
			return cmd.Help()
		}
		return (kuberunner.Connector{Config: *cfg.Kubernetes}).Install(cmd.Context())
	}})
	return root
}

func newSandboxCommand(options *commandOptions) *cobra.Command {
	root := &cobra.Command{Use: "sandbox", Hidden: true}
	root.AddCommand(&cobra.Command{Use: "receive", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error { return kuberunner.Receive(options.stdin, "/exchange") }})
	root.AddCommand(&cobra.Command{Use: "token", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error { return kuberunner.ReceiveToken(options.stdin, "/exchange") }})
	root.AddCommand(&cobra.Command{Use: "prepare", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return kuberunner.Prepare(cmd.Context(), "/exchange", kuberunner.SourceDirectory)
	}})
	root.AddCommand(&cobra.Command{Use: "run", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return kuberunner.Sandbox(cmd.Context(), "/exchange", kuberunner.SourceDirectory, "/home/agent")
	}})
	root.AddCommand(&cobra.Command{Use: "docker", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return dockerrunner.Sandbox(cmd.Context(), dockerrunner.ExchangeDirectory, dockerrunner.WorkDirectory, dockerrunner.HomeDirectory)
	}})
	root.AddCommand(&cobra.Command{Use: "tokens", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return dockerrunner.ReceiveTokens(dockerrunner.TokenDirectory, os.Getenv)
	}})
	root.AddCommand(&cobra.Command{Use: "step <name>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM, os.Interrupt)
		defer stop()
		if code := dockerrunner.RunStep(ctx, dockerrunner.ExchangeDirectory, args[0], options.stdin, cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
			return &runner.OutcomeError{State: runner.State(fmt.Sprintf("the step's container exited with status %d", code)), ExitCode: code}
		}
		return nil
	}})
	var allowed []string
	proxy := &cobra.Command{Use: "proxy", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return kuberunner.ServeProxy(cmd.Context(), ":3128", allowed)
	}}
	proxy.Flags().StringSliceVar(&allowed, "allow", nil, "Exact HTTPS destinations allowed by the operator")
	root.AddCommand(proxy)
	return root
}
