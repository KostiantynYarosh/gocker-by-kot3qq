// Command wingocker is the CLI client for the wingocker daemon.
// It communicates with wingockerd over a Windows Named Pipe.
//
// Usage:
//
//	wingocker [COMMAND] [OPTIONS]
//
// Examples:
//
//	wingocker pull mcr.microsoft.com/windows/nanoserver:ltsc2022
//	wingocker run --name web mcr.microsoft.com/windows/nanoserver:ltsc2022 cmd /c echo hello
//	wingocker ps
//	wingocker stop web
//	wingocker rm web
package main

import (
	"archive/tar"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	winio "github.com/Microsoft/go-winio"
	"github.com/spf13/cobra"
	"github.com/wingocker/wingocker/pkg/types"
)

const pipeName = `\\.\pipe\wingocker`

func main() {
	root := &cobra.Command{
		Use:   "wingocker",
		Short: "A Docker-like container runtime for Windows",
	}

	root.AddCommand(
		newBuildCmd(),
		newPullCmd(),
		newRunCmd(),
		newPsCmd(),
		newStartCmd(),
		newStopCmd(),
		newKillCmd(),
		newRmCmd(),
		newLogsCmd(),
		newInspectCmd(),
		newImagesCmd(),
		newRmiCmd(),
		newNetworkCmd(),
		newVolumeCmd(),
		newVersionCmd(),
		newSetupCmd(),
		newUninstallCmd(),
	)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

// ── HTTP client over Named Pipe ───────────────────────────────────────────────

func newClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return winio.DialPipeContext(ctx, pipeName)
			},
		},
	}
}

func apiURL(path string) string {
	return "http://wingocker/v1.41" + path
}

func doGet(path string, out interface{}) error {
	client := newClient()
	resp, err := client.Get(apiURL(path))
	if err != nil {
		return fmt.Errorf("cannot connect to wingockerd (is it running?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("daemon error: %s", body)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func doPost(path string, body interface{}, out interface{}) error {
	client := newClient()
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = strings.NewReader(string(data))
	}
	resp, err := client.Post(apiURL(path), "application/json", bodyReader)
	if err != nil {
		return fmt.Errorf("cannot connect to wingockerd: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("daemon error: %s", b)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func doDelete(path string) error {
	client := newClient()
	req, _ := http.NewRequest(http.MethodDelete, apiURL(path), nil)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot connect to wingockerd: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("daemon error: %s", b)
	}
	return nil
}

// ── Commands ──────────────────────────────────────────────────────────────────

func newBuildCmd() *cobra.Command {
	var (
		tags       []string
		dockerfile string
	)

	cmd := &cobra.Command{
		Use:   "build [OPTIONS] CONTEXT",
		Short: "Build an image from a Dockerfile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			contextDir := args[0]

			if dockerfile == "" {
				dockerfile = filepath.Join(contextDir, "Dockerfile")
			}

			// Read and validate the Dockerfile.
			if _, err := os.Stat(dockerfile); err != nil {
				return fmt.Errorf("Dockerfile not found at %s", dockerfile)
			}

			// Determine the Dockerfile name relative to the context dir so the
			// daemon knows which entry to look for inside the tar.
			dfRel, err := filepath.Rel(contextDir, dockerfile)
			if err != nil {
				dfRel = filepath.Base(dockerfile)
			}
			dfRel = filepath.ToSlash(dfRel)

			// Stream a tar of the context to a pipe so we don't buffer it all in RAM.
			pr, pw := io.Pipe()

			go func() {
				tw := tar.NewWriter(pw)
				err := filepath.Walk(contextDir, func(path string, info os.FileInfo, err error) error {
					if err != nil {
						return err
					}
					rel, err := filepath.Rel(contextDir, path)
					if err != nil {
						return err
					}
					rel = filepath.ToSlash(rel)
					if rel == "." {
						return nil
					}

					hdr, err := tar.FileInfoHeader(info, "")
					if err != nil {
						return err
					}
					hdr.Name = rel
					if err := tw.WriteHeader(hdr); err != nil {
						return err
					}
					if !info.Mode().IsRegular() {
						return nil
					}
					f, err := os.Open(path)
					if err != nil {
						return err
					}
					defer f.Close()
					_, err = io.Copy(tw, f)
					return err
				})
				if err != nil {
					pw.CloseWithError(err)
					return
				}
				tw.Close()
				pw.Close()
			}()

			// Build the query string.
			q := url.Values{}
			for _, t := range tags {
				q.Add("t", t)
			}
			q.Set("dockerfile", dfRel)

			// POST the tar to the daemon.
			client := newClient()
			resp, err := client.Post(
				apiURL("/images/build?"+q.Encode()),
				"application/x-tar",
				pr,
			)
			if err != nil {
				return fmt.Errorf("cannot connect to wingockerd: %w", err)
			}
			defer resp.Body.Close()

			// Stream build output directly to stdout.
			io.Copy(os.Stdout, resp.Body)
			return nil
		},
	}

	cmd.Flags().StringArrayVarP(&tags, "tag", "t", nil, "Name and optionally a tag (name:tag)")
	cmd.Flags().StringVarP(&dockerfile, "file", "f", "", "Path to Dockerfile (default: CONTEXT/Dockerfile)")
	return cmd
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Show the wingocker version",
		RunE: func(cmd *cobra.Command, args []string) error {
			var v map[string]string
			if err := doGet("/version", &v); err != nil {
				return err
			}
			fmt.Printf("Wingocker version: %s\n", v["Version"])
			fmt.Printf("API version:       %s\n", v["ApiVersion"])
			fmt.Printf("OS/Arch:           %s/%s\n", v["Os"], v["Arch"])
			return nil
		},
	}
}

func newPullCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pull IMAGE",
		Short: "Pull an image from a registry",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := args[0]
			fmt.Printf("Pulling %s...\n", ref)
			client := newClient()
			resp, err := client.Post(
				apiURL("/images/create?fromImage="+ref),
				"application/json",
				nil,
			)
			if err != nil {
				return fmt.Errorf("cannot connect to wingockerd: %w", err)
			}
			defer resp.Body.Close()
			io.Copy(os.Stdout, resp.Body)
			return nil
		},
	}
}

func newRunCmd() *cobra.Command {
	var (
		name    string
		network string
		env     []string
		ports   []string
		volumes []string
		detach  bool
		tty     bool
		stdin   bool
		memory  string
	)

	cmd := &cobra.Command{
		Use:   "run [OPTIONS] IMAGE [CMD...]",
		Short: "Create and start a container",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			image := args[0]
			containerCmd := args[1:]

			// Parse port bindings (-p hostPort:containerPort).
			portBindings := map[string][]map[string]string{}
			for _, p := range ports {
				parts := strings.SplitN(p, ":", 2)
				if len(parts) != 2 {
					return fmt.Errorf("invalid port spec %q, expected host:container", p)
				}
				hostPort, containerPort := parts[0], parts[1]
				portBindings[containerPort+"/tcp"] = []map[string]string{
					{"HostIp": "", "HostPort": hostPort},
				}
			}

			body := map[string]interface{}{
				"Image":      image,
				"Cmd":        containerCmd,
				"Env":        env,
				"Tty":        tty,
				"OpenStdin":  stdin,
				"HostConfig": map[string]interface{}{
					"PortBindings": portBindings,
					"Binds":        volumes,
					"NetworkMode":  network,
				},
			}

			var createResp map[string]string
			q := ""
			if name != "" {
				q = "?name=" + name
			}
			if err := doPost("/containers/create"+q, body, &createResp); err != nil {
				return err
			}

			id := createResp["Id"]
			fmt.Println(id[:12])

			if detach {
				return doPost("/containers/"+id+"/start", nil, nil)
			}

			// Start the container.
			if err := doPost("/containers/"+id+"/start", nil, nil); err != nil {
				return err
			}

			// Wait for the container to exit before reading logs.
			doPost("/containers/"+id+"/wait", nil, nil)

			// Print the captured stdout+stderr.
			client := newClient()
			resp, err := client.Get(apiURL("/containers/" + id + "/logs?stdout=1&stderr=1"))
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			io.Copy(os.Stdout, resp.Body)
			return nil
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "Container name")
	cmd.Flags().StringVar(&network, "network", "bridge", "Network to connect the container to")
	cmd.Flags().StringArrayVarP(&env, "env", "e", nil, "Environment variables")
	cmd.Flags().StringArrayVarP(&ports, "publish", "p", nil, "Port mappings host:container")
	cmd.Flags().StringArrayVarP(&volumes, "volume", "v", nil, "Volume mounts")
	cmd.Flags().BoolVarP(&detach, "detach", "d", false, "Run in background")
	cmd.Flags().BoolVarP(&tty, "tty", "t", false, "Allocate a pseudo-TTY")
	cmd.Flags().BoolVarP(&stdin, "interactive", "i", false, "Keep STDIN open")
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "Memory limit (e.g. 512m)")
	return cmd
}

func newPsCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "ps",
		Short: "List containers",
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "/containers/json"
			if all {
				path += "?all=1"
			}
			var containers []*types.Container
			if err := doGet(path, &containers); err != nil {
				return err
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
			fmt.Fprintln(w, "CONTAINER ID\tIMAGE\tCOMMAND\tSTATUS\tNAME")
			for _, c := range containers {
				cmdStr := strings.Join(append(c.Config.Entrypoint, c.Config.Cmd...), " ")
				if len(cmdStr) > 20 {
					cmdStr = cmdStr[:17] + "..."
				}
				fmt.Fprintf(w, "%s\t%s\t%q\t%s\t%s\n",
					c.ShortID,
					c.ImageName,
					cmdStr,
					c.Status,
					strings.TrimPrefix(c.Name, "/"),
				)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "Show all containers (not just running)")
	return cmd
}

func newStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start CONTAINER",
		Short: "Start a stopped container",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return doPost("/containers/"+args[0]+"/start", nil, nil)
		},
	}
}

func newStopCmd() *cobra.Command {
	var timeout int
	cmd := &cobra.Command{
		Use:   "stop CONTAINER",
		Short: "Stop a running container",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return doPost(fmt.Sprintf("/containers/%s/stop?t=%d", args[0], timeout), nil, nil)
		},
	}
	cmd.Flags().IntVarP(&timeout, "time", "t", 10, "Seconds to wait before kill")
	return cmd
}

func newKillCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "kill CONTAINER",
		Short: "Kill a running container",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return doPost("/containers/"+args[0]+"/kill", nil, nil)
		},
	}
}

func newRmCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "rm CONTAINER",
		Short: "Remove a container",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "/containers/" + args[0]
			if force {
				path += "?force=1"
			}
			return doDelete(path)
		},
	}
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Force remove running container")
	return cmd
}

func newLogsCmd() *cobra.Command {
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs CONTAINER",
		Short: "Fetch the logs of a container",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "/containers/" + args[0] + "/logs?stdout=1&stderr=1"
			if follow {
				path += "&follow=1"
			}
			client := newClient()
			resp, err := client.Get(apiURL(path))
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			io.Copy(os.Stdout, resp.Body)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Follow log output")
	return cmd
}

func newInspectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "inspect CONTAINER",
		Short: "Return low-level information on a container",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var result interface{}
			if err := doGet("/containers/"+args[0]+"/json", &result); err != nil {
				return err
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(result)
		},
	}
}

func newImagesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "images",
		Short: "List images",
		RunE: func(cmd *cobra.Command, args []string) error {
			var imgs []*types.Image
			if err := doGet("/images/json", &imgs); err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
			fmt.Fprintln(w, "REPOSITORY\tTAG\tIMAGE ID\tSIZE")
			for _, img := range imgs {
				repo, tag := "none", "none"
				if len(img.RepoTags) > 0 {
					parts := strings.SplitN(img.RepoTags[0], ":", 2)
					repo = parts[0]
					if len(parts) > 1 {
						tag = parts[1]
					}
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
					repo, tag, img.ShortID, humanSize(img.Size))
			}
			return w.Flush()
		},
	}
}

func newRmiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rmi IMAGE",
		Short: "Remove an image",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return doDelete("/images/" + args[0])
		},
	}
}

// ── Network sub-commands ──────────────────────────────────────────────────────

func newNetworkCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "network", Short: "Manage networks"}
	cmd.AddCommand(
		&cobra.Command{
			Use: "ls", Short: "List networks",
			RunE: func(cmd *cobra.Command, args []string) error {
				var nets []*types.Network
				if err := doGet("/networks", &nets); err != nil {
					return err
				}
				w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
				fmt.Fprintln(w, "NETWORK ID\tNAME\tDRIVER\tSUBNET")
				for _, n := range nets {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
						n.ID[:12], n.Name, n.Driver, n.Subnet)
				}
				return w.Flush()
			},
		},
		&cobra.Command{
			Use: "create NAME", Short: "Create a network", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				var result map[string]string
				return doPost("/networks/create", map[string]string{"Name": args[0]}, &result)
			},
		},
		&cobra.Command{
			Use: "rm NETWORK", Short: "Remove a network", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return doDelete("/networks/" + args[0])
			},
		},
	)
	return cmd
}

// ── Volume sub-commands ───────────────────────────────────────────────────────

func newVolumeCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "volume", Short: "Manage volumes"}
	cmd.AddCommand(
		&cobra.Command{
			Use: "ls", Short: "List volumes",
			RunE: func(cmd *cobra.Command, args []string) error {
				var result struct {
					Volumes []*types.Volume `json:"Volumes"`
				}
				if err := doGet("/volumes", &result); err != nil {
					return err
				}
				w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
				fmt.Fprintln(w, "DRIVER\tVOLUME NAME")
				for _, v := range result.Volumes {
					fmt.Fprintf(w, "%s\t%s\n", v.Driver, v.Name)
				}
				return w.Flush()
			},
		},
		&cobra.Command{
			Use: "create NAME", Short: "Create a volume", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				var v types.Volume
				return doPost("/volumes/create", map[string]string{"Name": args[0]}, &v)
			},
		},
		&cobra.Command{
			Use: "rm VOLUME", Short: "Remove a volume", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return doDelete("/volumes/" + args[0])
			},
		},
	)
	return cmd
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func humanSize(bytes int64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.1f GB", float64(bytes)/GB)
	case bytes >= MB:
		return fmt.Sprintf("%.1f MB", float64(bytes)/MB)
	case bytes >= KB:
		return fmt.Sprintf("%.1f KB", float64(bytes)/KB)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
