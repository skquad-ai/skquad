package controller

// S-507: a squad's own browsers-at-once setting sets its browser cap and
// the room its quota keeps for browser pods.

import (
	"context"
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	skquadv1 "github.com/skquad-ai/skquad/operator/internal/api/v1"
)

func squadWithModel(model string) *skquadv1.Squad {
	return &skquadv1.Squad{
		ObjectMeta: metav1.ObjectMeta{Name: "squad-br", Namespace: testNamespace},
		Spec: skquadv1.SquadSpec{
			SquadID:        brSquadID,
			Namespace:      "squad-br-ns",
			OperatingModel: apiextensionsv1.JSON{Raw: []byte(model)},
		},
	}
}

func TestSquadBrowsersAtOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		model string
		want  int
	}{
		{"", 3},
		{`{}`, 3},
		{`{"egress":{"hosts":["pypi.org"]}}`, 3},
		{`{"browsers":{}}`, 3},
		{`{"browsers":{"max_at_once":5}}`, 5},
		{`{"browsers":{"max_at_once":1}}`, 1},
		{`{"browsers":{"max_at_once":10}}`, 10},
		{`{"browsers":{"max_at_once":0}}`, 3},
		{`{"browsers":{"max_at_once":11}}`, 3},
		{`{"browsers":{"max_at_once":"5"}}`, 3},
		{`[1]`, 3},
	} {
		if got := squadBrowsersAtOnce(squadWithModel(tc.model), 3); got != tc.want {
			t.Errorf("model %q: got %d, want %d", tc.model, got, tc.want)
		}
	}
	if got := squadBrowsersAtOnce(nil, 3); got != 3 {
		t.Errorf("nil squad: got %d", got)
	}
	// With no platform cap, a squad's own value still applies.
	if got := squadBrowsersAtOnce(squadWithModel(`{"browsers":{"max_at_once":4}}`), 0); got != 4 {
		t.Errorf("no platform cap: got %d", got)
	}
}

// capEnv is brEnv with the squad's operating model set and running
// browsers for n other agents of the squad.
func capEnv(t *testing.T, model string, running int) (client.Client, *AgentReconciler, *skquadv1.Agent) {
	t.Helper()
	one := int32(1)
	objects := []client.Object{squadWithModel(model)}
	for i := 0; i < running; i++ {
		id := "bbbbbbbb-0000-0000-0000-00000000000" + string(rune('1'+i))
		objects = append(objects, &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "browser-" + id, Namespace: brNS, Labels: map[string]string{
				LabelBrowserMode: browserModePerAgent, labelSquadID: brSquadID, LabelAgentID: id,
			}},
			Spec: appsv1.DeploymentSpec{Replicas: &one},
		})
	}
	agent := brAgent("agent-limit", brAgentID, true)
	objects = append(objects, agent)
	scheme := testScheme(t)
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&skquadv1.Agent{}, &skquadv1.Squad{}, &appsv1.Deployment{}).
		WithObjects(objects...).
		Build()
	return c, &AgentReconciler{Client: c, Scheme: scheme, Browser: brConfig()}, agent
}

func TestReconcileBrowserSquadSettingRaisesCap(t *testing.T) {
	t.Parallel()
	// Platform cap 3, three running: the squad's 5 lets a fourth start.
	c, r, agent := capEnv(t, `{"browsers":{"max_at_once":5}}`, 3)
	reconcileAgent(t, r, agent)
	if err := brGet(t, c, "browser-"+brAgentID, &appsv1.Deployment{}); err != nil {
		t.Fatalf("under the squad's cap the Deployment is created: %v", err)
	}
	if got := brStatus(t, c, agent); got.Status.Browser != nil && got.Status.Browser.Phase == skquadv1.BrowserPhaseError {
		t.Fatalf("status.browser = %+v, want no error", got.Status.Browser)
	}
}

func TestReconcileBrowserSquadSettingLowersCap(t *testing.T) {
	t.Parallel()
	// Platform cap 3, one running: the squad's 1 blocks a second.
	c, r, agent := capEnv(t, `{"browsers":{"max_at_once":1}}`, 1)
	reconcileAgent(t, r, agent)
	if err := brGet(t, c, "browser-"+brAgentID, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
		t.Fatalf("at the squad's cap no Deployment is created, err = %v", err)
	}
	got := brStatus(t, c, agent)
	if got.Status.Browser == nil || got.Status.Browser.Phase != skquadv1.BrowserPhaseError || got.Status.Browser.Reason != "quota" {
		t.Fatalf("status.browser = %+v, want Error/quota", got.Status.Browser)
	}
}

func TestSquadQuotaFollowsSquadBrowserSetting(t *testing.T) {
	t.Parallel()
	squad := browserTestSquad()
	squad.Spec.OperatingModel = apiextensionsv1.JSON{Raw: []byte(`{"browsers":{"max_at_once":5}}`)}
	c, r := newSquadTestEnv(t, squad, operatorBrowserClusterRoleObj())
	r.Browser = brSquadConfig()
	r.OperatorServiceAccountName = "skquad-operator"
	if err := reconcileSquadTwiceErr(t, r, squad); err != nil {
		t.Fatal(err)
	}
	var quota corev1.ResourceQuota
	if err := getIn(c, squad.Spec.Namespace, defaultSquadQuotaName, &quota); err != nil {
		t.Fatal(err)
	}
	// TestSquadReconcilerBrowserSquadMode's values for 3 browsers, plus two
	// more at 100m/1Gi requests and 1 CPU/1Gi limits each.
	want := map[corev1.ResourceName]string{
		corev1.ResourcePods:           "25",
		corev1.ResourceRequestsCPU:    "4500m",
		corev1.ResourceRequestsMemory: "13Gi",
		corev1.ResourceLimitsCPU:      "13",
		corev1.ResourceLimitsMemory:   "21Gi",
	}
	for name, w := range want {
		got := quota.Spec.Hard[name]
		if got.Cmp(resource.MustParse(w)) != 0 {
			t.Errorf("quota %s = %s, want %s", name, got.String(), w)
		}
	}
}

// checkBrowserScaleUp: the per-squad cap applies only to a scale-up from
// zero, and a cap of 0 is no cap.
func TestCheckBrowserScaleUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	quota := func(t *testing.T, res *browserResult, err error) {
		t.Helper()
		if err != nil || res == nil || res.status == nil || res.status.Reason != "quota" {
			t.Fatalf("got %+v, %v; want the quota result", res, err)
		}
	}
	allowed := func(t *testing.T, res *browserResult, err error) {
		t.Helper()
		if err != nil || res != nil {
			t.Fatalf("got %+v, %v; want nil, nil", res, err)
		}
	}

	t.Run("scale-up from zero at the cap is refused", func(t *testing.T) {
		_, r, agent := capEnv(t, `{"browsers":{"max_at_once":1}}`, 1)
		res, err := r.checkBrowserScaleUp(ctx, agent, brNS, nil, 0, 1)
		quota(t, res, err)
	})
	t.Run("scale-up from zero under the cap goes on", func(t *testing.T) {
		_, r, agent := capEnv(t, `{"browsers":{"max_at_once":2}}`, 1)
		res, err := r.checkBrowserScaleUp(ctx, agent, brNS, nil, 0, 1)
		allowed(t, res, err)
	})
	t.Run("a running browser is not re-checked", func(t *testing.T) {
		_, r, agent := capEnv(t, `{"browsers":{"max_at_once":1}}`, 1)
		res, err := r.checkBrowserScaleUp(ctx, agent, brNS, nil, 1, 1)
		allowed(t, res, err)
	})
	t.Run("scaling to zero is not checked", func(t *testing.T) {
		_, r, agent := capEnv(t, `{"browsers":{"max_at_once":1}}`, 1)
		res, err := r.checkBrowserScaleUp(ctx, agent, brNS, nil, 0, 0)
		allowed(t, res, err)
	})
	t.Run("no cap", func(t *testing.T) {
		_, r, agent := capEnv(t, "", 5)
		r.Browser.MaxPerSquad = 0
		res, err := r.checkBrowserScaleUp(ctx, agent, brNS, nil, 0, 1)
		allowed(t, res, err)
	})
	t.Run("a squad list error fails the check", func(t *testing.T) {
		c, r, agent := capEnv(t, "", 0)
		boom := errors.New("boom")
		r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
			List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, ok := list.(*skquadv1.SquadList); ok {
					return boom
				}
				return cl.List(ctx, list, opts...)
			},
		})
		if res, err := r.checkBrowserScaleUp(ctx, agent, brNS, nil, 0, 1); !errors.Is(err, boom) || res != nil {
			t.Fatalf("got %+v, %v; want nil, boom", res, err)
		}
	})
}
