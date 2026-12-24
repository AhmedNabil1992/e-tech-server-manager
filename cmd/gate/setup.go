package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	"golang.org/x/term"

	"servergate/deploy"
	"servergate/internal/auth"
	"servergate/internal/config"
	"servergate/internal/docker"
)

// image is the image setup writes into .env. The Dockerfile sets it at build time.
var image = "ghcr.io/magdyelsayyad/server-gate:latest"

const setupUsage = `Writes docker-compose.yml, nginx.conf and .env for Server Gate into a folder.

  docker run --rm -it \
    -v /var/run/docker.sock:/var/run/docker.sock \
    -v /opt/server-gate:/out \
    ghcr.io/magdyelsayyad/server-gate setup

  cd /opt/server-gate && docker compose up -d

Options:
`

// setup installs the gate's files into a folder mounted from the host. It never
// overwrites .env, and only rewrites the other files with -force.
func setup(args []string) int {
	fl := flag.NewFlagSet("setup", flag.ContinueOnError)
	fl.Usage = func() { fmt.Fprint(os.Stderr, setupUsage); fl.PrintDefaults() }
	dir := fl.String("dir", "/out", "folder to write into (mount the host folder here)")
	nginxName := fl.String("nginx", "", "drive this nginx container you already run, instead of the bundled one")
	bundled := fl.Bool("bundled", false, "start the gate's own nginx on ports 80/443, even if another container uses port 80")
	user := fl.String("user", "admin", "admin username")
	img := fl.String("image", image, "image to run")
	force := fl.Bool("force", false, "rewrite docker-compose.yml and nginx.conf if they exist (.env is never touched)")
	port := fl.Int("port", 0, "open the gate directly at http://<server-ip>:<port> on every network interface (default: localhost:7070 only, reached through an SSH tunnel)")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *port != 0 && (*port < 1 || *port > 65535 || *port == 80 || *port == 443) {
		fmt.Fprintln(os.Stderr, "-port must be between 1 and 65535, and not 80 or 443 (nginx uses those).")
		return 2
	}
	if *bundled && *nginxName != "" {
		fmt.Fprintln(os.Stderr, "Use either -bundled or -nginx, not both.")
		return 2
	}
	if st, err := os.Stat(*dir); err != nil || !st.IsDir() {
		fmt.Fprintf(os.Stderr, "%s is not mounted. Add  -v /opt/server-gate:%s  to the docker run command.\n", *dir, *dir)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dc := docker.New("/var/run/docker.sock")
	_, dockerErr := dc.Version(ctx)
	hostDir := hostPath(ctx, dc, dockerErr == nil, *dir)

	if err := os.MkdirAll(filepath.Join(*dir, "state"), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	for _, d := range []string{"data", "vhosts", "certs"} {
		if err := os.MkdirAll(filepath.Join(*dir, "state", d), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	for _, f := range []struct {
		name string
		data []byte
	}{{"docker-compose.yml", deploy.Compose}, {"nginx.conf", deploy.NginxConf}} {
		wrote, err := writeFile(filepath.Join(*dir, f.name), f.data, 0o644, *force)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if wrote {
			fmt.Printf("Wrote %s\n", f.name)
		} else {
			fmt.Printf("Kept the existing %s (use -force to replace it)\n", f.name)
		}
	}

	envPath := filepath.Join(*dir, ".env")
	if _, err := os.Stat(envPath); err == nil {
		fmt.Println("Kept the existing .env")
		if *port != 0 {
			fmt.Printf("-port was not applied, because .env already exists. To open the gate on port %d, set\n", *port)
			fmt.Printf("GATE_BIND=0.0.0.0 and GATE_PORT=%d in .env, then run docker compose up -d.\n", *port)
		}
		fmt.Printf("\nNext:  cd %s && docker compose pull && docker compose up -d\n", hostDir)
		return 0
	}

	// Which nginx will the gate drive?
	existing := *nginxName
	if !*bundled && existing == "" {
		if dockerErr != nil {
			fmt.Println("Docker socket not mounted, so I can't look for a running nginx: using the bundled one.")
		} else if name := port80Container(ctx, dc); name != "" && name != "gate-nginx" {
			existing = name
			fmt.Printf("Found container %q on port 80: the gate will drive it. (Use -bundled to run the gate's own nginx instead.)\n", name)
		} else {
			fmt.Println("No container on port 80: the gate will run its own nginx on ports 80 and 443.")
		}
	}

	pass, generated, err := adminPassword(*user)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	v := struct {
		Image, Nginx, User, Password, Bind string
		Port                               int
		Bundled, Public                    bool
	}{Image: *img, Nginx: "gate-nginx", User: *user, Password: pass, Bundled: existing == "",
		Bind: "127.0.0.1", Port: 7070}
	if *port != 0 {
		v.Bind, v.Port, v.Public = "0.0.0.0", *port, true
	}
	if existing != "" {
		v.Nginx = existing
	}
	var buf bytes.Buffer
	if err := template.Must(template.New("env").Parse(deploy.EnvTemplate)).Execute(&buf, v); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if _, err := writeFile(envPath, buf.Bytes(), 0o600, false); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("Wrote .env")

	fmt.Printf("\nDone. Start the gate:\n\n    cd %s && docker compose up -d\n\n", hostDir)
	if v.Public {
		fmt.Printf("Then open http://<this-server's-ip>:%d in a browser and sign in as %q\n", v.Port, *user)
	} else {
		fmt.Println("Then, from your own computer:")
		fmt.Println("    ssh -L 7070:127.0.0.1:7070 <you>@<this-server>")
		fmt.Printf("    open http://localhost:7070 and sign in as %q\n", *user)
	}
	if generated {
		fmt.Printf("    password: %s   (saved in .env)\n", pass)
	}
	if v.Public {
		fmt.Println("\nThe gate is open to the whole internet over plain HTTP, and anyone who signs in is root")
		fmt.Println("on this server. Once you're in, add your IP under Settings -> Who can open the gate, and")
		fmt.Println("give the gate its own HTTPS domain.")
	}
	if existing != "" {
		fmt.Printf("\nOne-time step for your nginx (%q): mount the gate's folders into it, read-only,\n", existing)
		fmt.Println("and include them inside http { } of its nginx.conf, then recreate that container:")
		fmt.Printf("    %s/state/vhosts -> /etc/nginx/gate.d\n", hostDir)
		fmt.Printf("    %s/state/certs  -> /etc/nginx/gate-certs\n", hostDir)
		fmt.Println("    include /etc/nginx/gate.d/*.conf;")
		fmt.Println("The gate's Nginx page shows when this is done.")
	}
	return 0
}

// hostPath finds where dir comes from on the host, by inspecting this container.
func hostPath(ctx context.Context, dc *docker.Client, dockerOK bool, dir string) string {
	if dockerOK {
		if self, err := os.Hostname(); err == nil {
			if c, err := dc.Inspect(ctx, self); err == nil {
				for _, m := range c.Mounts {
					if filepath.Clean(m.Destination) == filepath.Clean(dir) {
						return m.Source
					}
				}
			}
		}
	}
	return "<the folder you mounted>"
}

// port80Container returns the running container that publishes host port 80, if any.
func port80Container(ctx context.Context, dc *docker.Client) string {
	list, err := dc.Containers(ctx, false)
	if err != nil {
		return ""
	}
	for _, c := range list {
		for _, p := range c.Ports {
			if p.PublicPort == 80 && len(c.Names) > 0 {
				return strings.TrimPrefix(c.Names[0], "/")
			}
		}
	}
	return ""
}

// adminPassword takes GATE_ADMIN_PASSWORD from the environment, asks for one on a
// terminal, or generates one.
func adminPassword(user string) (pass string, generated bool, err error) {
	if p := os.Getenv("GATE_ADMIN_PASSWORD"); p != "" {
		return p, false, checkPassword(p)
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return auth.RandomToken(15), true, nil
	}
	for {
		fmt.Printf("Admin password for %q (at least %d characters, Enter = generate one): ", user, config.MinPassword)
		b, err := term.ReadPassword(fd)
		fmt.Println()
		if err != nil {
			return "", false, err
		}
		p := string(b)
		if p == "" {
			return auth.RandomToken(15), true, nil
		}
		if err := checkPassword(p); err != nil {
			fmt.Println(err)
			continue
		}
		fmt.Print("Repeat it: ")
		b2, err := term.ReadPassword(fd)
		fmt.Println()
		if err != nil {
			return "", false, err
		}
		if string(b2) != p {
			fmt.Println("They don't match. Try again.")
			continue
		}
		return p, false, nil
	}
}

func checkPassword(p string) error {
	switch {
	case len(p) < config.MinPassword:
		return fmt.Errorf("the password needs at least %d characters", config.MinPassword)
	case strings.ContainsAny(p, "'\n\r"):
		return errors.New("the password can't contain a single quote or a line break")
	}
	return nil
}

// writeFile writes data unless the file exists and force is false.
func writeFile(path string, data []byte, mode fs.FileMode, force bool) (bool, error) {
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !force {
		flags |= os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, mode)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return false, err
	}
	return true, f.Close()
}
