package agent

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/node"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/node/docker"
	"github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
)

type universalPodAccess struct {
	request func(context.Context, string, string, string, any, any) error
	session string
	listed  []api.UniversalPod
}

func (a universalPodAccess) List(ctx context.Context) ([]api.UniversalPod, error) {
	// One snapshot per pass; Runner re-reads each target before execution.
	return a.listed, ctx.Err()
}
func (a universalPodAccess) Get(ctx context.Context, name string) (*api.UniversalPod, error) {
	var out api.UniversalPod
	err := a.request(ctx, http.MethodGet, "/universalpods/"+url.PathEscape(name), a.session, nil, &out)
	return &out, err
}
func (a universalPodAccess) Publish(ctx context.Context, name string, o api.UniversalPodObservation) error {
	return a.request(ctx, http.MethodPut, "/universalpods/"+url.PathEscape(name)+"/observation", a.session, o, nil)
}

// dockerOwnershipToken is persisted under the already-held private node-state
// lock. Losing it blocks adoption rather than guessing ownership from names.
func dockerOwnershipToken(dir string) (string, error) {
	path := filepath.Join(dir, "docker-owner-token")
	data, err := readNodeState(path)
	if err == nil {
		info, e := os.Lstat(path)
		token := strings.TrimSpace(string(data))
		decoded, decodeErr := hex.DecodeString(token)
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || decodeErr != nil || len(decoded) != 32 {
			return "", fmt.Errorf("invalid Docker ownership token state")
		}
		return token, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	token, err := newNodeInstance()
	if err != nil {
		return "", err
	}
	if err = writeNodeState(dir, path, []byte(token)); err != nil {
		return "", err
	}
	return token, nil
}

func (a *Agent) newDockerExecution(identity apis.NodeServiceIdentity) (func(context.Context, string, apis.NodeDesired) error, func(), error) {
	engine, err := docker.NewClient(a.config.DockerEndpoint)
	if err != nil {
		return nil, nil, err
	}
	token, err := dockerOwnershipToken(a.config.NodeStateDir)
	if err != nil {
		engine.Close()
		return nil, nil, err
	}
	driver := &docker.Driver{Engine: engine, OwnerToken: token}
	run := func(ctx context.Context, session string, desired apis.NodeDesired) error {
		var targets apis.UniversalPodTargets
		if err := a.nodeServiceRequest(ctx, http.MethodGet, "/universalpods", session, nil, &targets); err != nil {
			return err
		}
		if targets.Node.NodeUID != desired.UID || targets.Node.NodeID != identity.NodeID || targets.Node.ClusterID != identity.ClusterID || targets.Node.TenantID != identity.TenantID {
			return fmt.Errorf("server execution node identity mismatch")
		}
		access := universalPodAccess{request: a.nodeServiceRequest, session: session, listed: targets.Items}
		driver.Authorize = func(ctx context.Context, p *api.UniversalPod) error {
			current, err := access.Get(ctx, p.Name)
			if err != nil {
				return err
			}
			if current.UID != p.UID || current.Generation != p.Generation || !reflect.DeepEqual(current.Spec, p.Spec) || (!current.DeletionTimestamp.IsZero() && !current.Spec.Execution.Stopped) {
				return fmt.Errorf("execution authorization changed before Docker effect")
			}
			if !p.Spec.Execution.Stopped && universalpod.TerminalRun(current) {
				return fmt.Errorf("terminal evidence changed before Docker effect")
			}
			return nil
		}
		runner := node.Runner{Access: access, Driver: driver, Node: targets.Node}
		return runner.Reconcile(ctx)
	}
	return run, engine.Close, nil
}
