package controller

import (
	"context"
	"errors"
	"sync"

	greenhousev1alpha1 "github.com/cloudoperators/greenhouse/api/v1alpha1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/operational-context-graph/operational-context-graph/services/connectors/greenhouse-connector/internal/publisher"
)

// stubPublisher records Publish calls and can be configured to return an error.
type stubPublisher struct {
	mu      sync.Mutex
	calls   []publishCall
	failErr error
}

type publishCall struct {
	logicalArtifactID string
	schemaVersion     string
	namespace         string
	name              string
}

func (s *stubPublisher) Publish(_ context.Context, logicalArtifactID, schemaVersion, namespace, name string, _ any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failErr != nil {
		return s.failErr
	}
	s.calls = append(s.calls, publishCall{logicalArtifactID, schemaVersion, namespace, name})
	return nil
}

func (s *stubPublisher) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func (s *stubPublisher) lastCall() publishCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[len(s.calls)-1]
}

var _ publisher.Publisher = &stubPublisher{}

var _ = Describe("ClusterReconciler", func() {
	const (
		clusterName      = "test-cluster"
		clusterNamespace = "default"
	)

	var (
		reconciler *ClusterReconciler
		stub       *stubPublisher
		req        ctrl.Request
	)

	BeforeEach(func() {
		stub = &stubPublisher{}
		reconciler = &ClusterReconciler{
			Client:    k8sClient,
			Publisher: stub,
		}
		req = ctrl.Request{NamespacedName: types.NamespacedName{Name: clusterName, Namespace: clusterNamespace}}
	})

	Context("when the Cluster exists", func() {
		BeforeEach(func() {
			cluster := &greenhousev1alpha1.Cluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      clusterName,
					Namespace: clusterNamespace,
				},
				Spec: greenhousev1alpha1.ClusterSpec{
					AccessMode: greenhousev1alpha1.ClusterAccessModeDirect,
				},
			}
			Expect(k8sClient.Create(ctx, cluster)).To(Succeed())
			DeferCleanup(func() {
				_ = k8sClient.Delete(ctx, cluster, &client.DeleteOptions{})
			})
		})

		It("publishes the Cluster with correct artifact type and schema version", func() {
			result, err := reconciler.Reconcile(ctx, req)

			Expect(err).NotTo(HaveOccurred())
			Expect(result).To(Equal(ctrl.Result{}))
			Expect(stub.callCount()).To(Equal(1))
			call := stub.lastCall()
			Expect(call.logicalArtifactID).To(Equal("greenhouse.Cluster"))
			Expect(call.schemaVersion).To(Equal("0.1.0"))
			Expect(call.namespace).To(Equal(clusterNamespace))
			Expect(call.name).To(Equal(clusterName))
		})

		It("returns an error when the publisher fails", func() {
			stub.failErr = errors.New("data-ingestion unavailable")

			result, err := reconciler.Reconcile(ctx, req)

			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("data-ingestion unavailable"))
			Expect(result).To(Equal(ctrl.Result{}))
		})
	})

	Context("when the Cluster does not exist", func() {
		It("skips reconciliation without error", func() {
			result, err := reconciler.Reconcile(ctx, req)

			Expect(err).NotTo(HaveOccurred())
			Expect(result).To(Equal(ctrl.Result{}))
			Expect(stub.callCount()).To(Equal(0))
		})
	})
})
