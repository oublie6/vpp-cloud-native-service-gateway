package controller

import (
	"context"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

const auditPageSize = 200

// listSourceResources queries immutable selectable CRD fields directly, not a
// custom informer index (which is not supported by the API server).
func listSourceResources(ctx context.Context, reader client.Reader, key client.ObjectKey) ([]network.VPPService, error) {
	var items []network.VPPService
	continuation := ""
	for {
		var page network.VPPServiceList
		if err := reader.List(ctx, &page, client.MatchingFields{
			SourceNamespaceField: key.Namespace,
			SourceNameField:      key.Name,
		}, client.Limit(auditPageSize), client.Continue(continuation)); err != nil {
			return nil, err
		}
		items = append(items, page.Items...)
		continuation = page.Continue
		if continuation == "" {
			return items, nil
		}
	}
}

// orphanAudit is a leader-only, paginated safety net for lost watch events.
// It queues the same Service key as the normal controller, never deletes CRs
// directly, and never schedules ordinary Services without generated CRs.
type orphanAudit struct {
	reader   client.Reader
	events   chan<- event.GenericEvent
	interval time.Duration
}

func (*orphanAudit) NeedLeaderElection() bool { return true }

func (a *orphanAudit) Start(ctx context.Context) error {
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()
	for {
		if err := a.scan(ctx); err != nil && ctx.Err() == nil {
			ctrl.LoggerFrom(ctx).Error(err, "orphan audit failed; retry next interval")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (a *orphanAudit) scan(ctx context.Context) error {
	continuation := ""
	for {
		var page network.VPPServiceList
		if err := a.reader.List(ctx, &page, client.Limit(auditPageSize), client.Continue(continuation)); err != nil {
			return err
		}
		for i := range page.Items {
			v := &page.Items[i]
			if v.Spec.SourceUID == "" {
				continue
			}
			select {
			case a.events <- event.GenericEvent{Object: v.DeepCopy()}:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		continuation = page.Continue
		if continuation == "" {
			return nil
		}
	}
}
