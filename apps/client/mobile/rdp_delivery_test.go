package mobile

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRDPCopyDeliveryRejectsMissingLeaseWithoutStartingFiles(t *testing.T) {
	for _, action := range []string{"rdp_copy_deliver", "rdp_copy_delivery_status", "rdp_copy_delivery_cancel"} {
		c := &Core{}
		r := httptest.NewRequest("POST", "/v1/files/action", strings.NewReader(`{"action":"`+action+`","ticket":"missing"}`))
		w := httptest.NewRecorder()
		c.handleFileAction(w, r)
		if w.Code != 409 || c.files != nil {
			t.Fatalf("%s: status=%d files=%v", action, w.Code, c.files != nil)
		}
	}
}
