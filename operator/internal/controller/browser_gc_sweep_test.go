package controller

// The two passes of OrphanBrowserGC.Sweep: Deployments, then Services.

import (
	"context"
	"errors"
	"reflect"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var gcSweepSelector = client.MatchingLabels{LabelBrowserMode: browserModePerAgent, labelManagedBy: managedBy}

func gcSweepDeployment(namespace, agentID string) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "browser-" + agentID, Namespace: namespace, Labels: perAgentLabels(agentID)}}
}

func gcSweepService(namespace, agentID string) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "browser-" + agentID, Namespace: namespace, Labels: perAgentLabels(agentID)}}
}

func TestOrphanBrowserGCSweepDeployments(t *testing.T) {
	t.Parallel()
	deadID := "dddddddd-0000-0000-0000-000000000002"
	const otherSquadNS = "squad-other"
	c, _ := brEnv(t, brConfig(),
		gcSweepDeployment(brNS, brAgentID),
		gcSweepDeployment(brSquadNS, deadID),
		gcSweepDeployment("kube-system", deadID),
	)
	expected := map[string]string{brAgentID: brNS}
	scope := map[string]bool{brNS: true, brSquadNS: true, otherSquadNS: true}

	for _, tc := range []struct {
		name     string
		inSquad  bool
		wantList []string
	}{
		// Browser mode lists Services where a browser Deployment is.
		{"browser mode", false, []string{brNS, brSquadNS}},
		// Squad mode lists them in every namespace in scope.
		{"squad mode", true, []string{brNS, brSquadNS, otherSquadNS}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gc := &OrphanBrowserGC{Client: c, Namespace: brNS, NamePrefix: "browser-", InSquadNamespace: tc.inSquad}
			orphans := map[types.NamespacedName]struct{}{}
			listIn, err := gc.sweepDeployments(context.Background(), gcSweepSelector, expected, scope, orphans)
			if err != nil {
				t.Fatal(err)
			}
			if got := sortedKeys(listIn); !reflect.DeepEqual(got, tc.wantList) {
				t.Errorf("services listed in %v, want %v", got, tc.wantList)
			}
			want := map[types.NamespacedName]struct{}{{Namespace: brSquadNS, Name: "browser-" + deadID}: {}}
			if !reflect.DeepEqual(orphans, want) {
				t.Errorf("orphans = %v, want %v (kube-system is out of scope)", orphans, want)
			}
		})
	}
}

func TestOrphanBrowserGCSweepDeploymentsListError(t *testing.T) {
	t.Parallel()
	base, _ := brEnv(t, brConfig())
	boom := errors.New("boom")
	c := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*appsv1.DeploymentList); ok {
				return boom
			}
			return cl.List(ctx, list, opts...)
		},
	})
	gc := &OrphanBrowserGC{Client: c, Namespace: brNS}
	if _, err := gc.sweepDeployments(context.Background(), gcSweepSelector, nil, map[string]bool{brNS: true}, map[types.NamespacedName]struct{}{}); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

// servicesForbiddenIn refuses to list Services in the given namespace.
func servicesForbiddenIn(t *testing.T, namespace string, objects ...client.Object) client.Client {
	t.Helper()
	base, _ := brEnv(t, brConfig(), objects...)
	return interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*corev1.ServiceList); ok {
				var lo client.ListOptions
				lo.ApplyOptions(opts)
				if lo.Namespace == namespace {
					return apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", errors.New("no list"))
				}
			}
			return cl.List(ctx, list, opts...)
		},
	})
}

func TestOrphanBrowserGCSweepServices(t *testing.T) {
	t.Parallel()
	deadID := "dddddddd-0000-0000-0000-000000000003"
	expected := map[string]string{brAgentID: brNS}

	t.Run("collects orphans and skips a squad namespace it may not list", func(t *testing.T) {
		c := servicesForbiddenIn(t, "squad-locked",
			gcSweepService(brNS, brAgentID),
			gcSweepService(brNS, deadID),
			gcSweepService(brSquadNS, brAgentID),
		)
		gc := &OrphanBrowserGC{Client: c, Namespace: brNS, NamePrefix: "browser-"}
		orphans := map[types.NamespacedName]struct{}{}
		if err := gc.sweepServices(context.Background(), gcSweepSelector, expected, []string{brNS, brSquadNS, "squad-locked"}, orphans); err != nil {
			t.Fatal(err)
		}
		want := map[types.NamespacedName]struct{}{
			{Namespace: brNS, Name: "browser-" + deadID}:         {},
			{Namespace: brSquadNS, Name: "browser-" + brAgentID}: {},
		}
		if !reflect.DeepEqual(orphans, want) {
			t.Errorf("orphans = %v, want %v", orphans, want)
		}
	})

	t.Run("fails when it may not list the browser namespace", func(t *testing.T) {
		c := servicesForbiddenIn(t, brNS)
		gc := &OrphanBrowserGC{Client: c, Namespace: brNS, NamePrefix: "browser-"}
		err := gc.sweepServices(context.Background(), gcSweepSelector, expected, []string{brNS}, map[types.NamespacedName]struct{}{})
		if !apierrors.IsForbidden(err) {
			t.Fatalf("err = %v, want Forbidden", err)
		}
	})
}
