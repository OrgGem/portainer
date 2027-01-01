package stackutils

import (
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/logs"
	"github.com/portainer/portainer/pkg/libstack"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/dotenv"
	composetypes "github.com/compose-spec/compose-go/v2/types"
)

// BuildEnvMap returns the variables that the deployment of stack interpolates
// its Compose files from. Validation has to use exactly these: a variable that
// only the validator can see, such as PATH, lets a file pass as one thing and be
// deployed as another.
func BuildEnvMap(stack *portainer.Stack) (map[string]string, error) {
	if stack.Type == portainer.DockerSwarmStack {
		return swarmEnvMap(stack), nil
	}

	env := composetypes.NewMapping(libstack.ComposeInheritedEnvVars())

	// With stack variables, the deployment reads only the env file written from
	// them, which starts with the default .env file.
	if len(stack.Env) > 0 {
		var content strings.Builder
		if err := WriteEnvFile(&content, stack); err != nil {
			return nil, err
		}
		vars, err := dotenv.ParseWithLookup(strings.NewReader(content.String()), env.Resolve)
		if err != nil {
			return nil, fmt.Errorf("failed to parse stack environment variables: %w", err)
		}
		return env.Merge(vars), nil
	}

	options, err := cli.NewProjectOptions(nil,
		cli.WithWorkingDirectory(filesystem.JoinPaths(stack.ProjectPath, path.Dir(stack.EntryPoint))),
		cli.WithEnv(libstack.ComposeInheritedEnvVars()),
		cli.WithEnvFiles(),
		func(o *cli.ProjectOptions) error {
			if files, ok := o.Environment["COMPOSE_ENV_FILES"]; ok && len(o.EnvFiles) == 0 {
				o.EnvFiles = strings.Split(files, ",")
			}
			return nil
		},
		cli.WithDotEnv,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to read the environment file: %w", err)
	}
	return options.Environment, nil
}

// swarmEnvMap mirrors the Swarm deployer, which reads no env file and takes the
// stack variables as they are written.
func swarmEnvMap(stack *portainer.Stack) map[string]string {
	env := map[string]string{}
	add := func(pair string) {
		if k, v, _ := strings.Cut(pair, "="); k != "" {
			env[k] = v
		}
	}
	for _, e := range libstack.PortainerEnvVars() {
		add(e)
	}
	for _, pair := range stack.Env {
		add(pair.Name + "=" + pair.Value)
	}
	return env
}

// WriteEnvFile writes the env file of a Compose stack with variables of its own:
// the default .env file, then those variables.
func WriteEnvFile(w io.Writer, stack *portainer.Stack) error {
	defaultEnv := filesystem.JoinPaths(stack.ProjectPath, path.Dir(stack.EntryPoint), ".env")
	// A file that cannot be opened is left out.
	if file, err := os.Open(defaultEnv); err == nil {
		defer logs.CloseAndLogErr(file)
		if _, err := io.Copy(w, file); err == nil {
			if _, err := fmt.Fprintln(w); err != nil {
				return fmt.Errorf("failed to copy default env file: %w", err)
			}
		}
	}

	for _, v := range stack.Env {
		if _, err := fmt.Fprintf(w, "%s=%s\n", v.Name, v.Value); err != nil {
			return fmt.Errorf("failed to copy config env vars: %w", err)
		}
	}
	return nil
}
