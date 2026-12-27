package objects

import (
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/validator"
)

// kindDevice is the one private kind that a file may declare: a managed device with the
// digest of its credential, made by `kudurru devices provision` for the nodes of a static
// cluster (dev-docs/device-agent.md 4.2). It is no public kind, so the CRD validator does
// not know it, and only the loader of a node with the SQLite store accepts it: on
// Kubernetes the devices are Secrets that the API writes. Enrollment tokens are not
// accepted from any file.
const kindDevice = store.Kind(devicev1.KindDevice)

const deviceHint = "kudurru devices provision --offline makes this document for objects.d on nodes with the SQLite store"

var deviceGVK = v1alpha1.GroupVersion.WithKind(devicev1.KindDevice)

// newTyped returns an empty typed object of a kind that this reconciler accepts.
func (r *reconciler) newTyped(gvk schema.GroupVersionKind) (store.Object, error) {
	if gvk == deviceGVK && r.devices {
		return &devicev1.Device{TypeMeta: metav1.TypeMeta{APIVersion: gvk.GroupVersion().String(), Kind: gvk.Kind}}, nil
	}
	return newObject(gvk)
}

// decodeDevice reads and checks a Device document; an unknown field is an error, as for
// every other kind.
func decodeDevice(u *unstructured.Unstructured) (*devicev1.Device, error) {
	d := &devicev1.Device{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(u.Object, d, true); err != nil {
		return nil, err
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	if d.Spec.EnrolledVia != devicev1.ViaFile || d.Spec.State == devicev1.StatePending {
		return nil, fmt.Errorf("%w: a device in a file is active or disabled and has spec.enrolledVia: %s", devicev1.ErrInvalid, devicev1.ViaFile)
	}
	return d, nil
}

// typed checks a document by the rules of its kind and returns the object to store, or
// what a diagnosis says about it. validate is the check of the public kinds.
func (p *pass) typed(it item, u *unstructured.Unstructured, validate func(*unstructured.Unstructured) (store.Object, error)) (obj store.Object, refusal *Diagnosis) {
	if it.key.Kind == kindDevice {
		d, err := decodeDevice(u)
		if err != nil {
			return nil, &Diagnosis{Reason: ReasonInvalid, Message: err.Error(), Hint: deviceHint}
		}
		return d, nil
	}
	obj, err := validate(u)
	if err == nil {
		return obj, nil
	}
	refusal = &Diagnosis{Reason: ReasonInvalid, Message: err.Error()}
	if ve, ok := validator.AsError(err); ok {
		refusal.Hint, refusal.Fields = ve.Hint(), ve.Fields()
	} else if errors.Is(err, validator.ErrUnknownKind) {
		refusal.Reason = ReasonUnknownKind
	}
	return nil, refusal
}
