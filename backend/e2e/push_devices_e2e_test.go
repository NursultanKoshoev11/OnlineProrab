//go:build e2e

package e2e

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	devicesOwnerPhone  = "+996700000009"
	devicesWorkerPhone = "+996700000010"
	devicesProject     = "10000000-0000-0000-0000-000000000006"

	// The app registers a Firebase installation ID, not a raw FCM token, and
	// tells the API which kind of phone it is. These stand in for one foreman
	// carrying an Android phone and an iPhone.
	androidInstallation = "e2e-fid-bakyt-android"
	iPhoneInstallation  = "e2e-fid-bakyt-iphone"
	workerInstallation  = "e2e-fid-worker-android"
)

// TestPushReachesEveryDeviceOfAMember covers push delivery the way the app
// actually registers phones: a Firebase installation ID per device, with the
// platform named. The older notification suite registers raw tokens, which no
// released build sends any more, so without this test the path every real
// iPhone and Android phone takes is never exercised.
//
// It also covers the two things that go wrong once an app lives on real
// phones: a device whose app was removed must stop costing a delivery
// attempt, and a phone handed to a colleague must stop showing the previous
// owner's projects.
func TestPushReachesEveryDeviceOfAMember(t *testing.T) {
	baseURL := strings.TrimRight(os.Getenv("E2E_BASE_URL"), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8080"
	}
	fcmURL := strings.TrimRight(os.Getenv("E2E_FAKE_FCM_URL"), "/")
	if fcmURL == "" {
		fcmURL = "http://127.0.0.1:8090"
	}
	client := &apiClient{baseURL: baseURL, http: &http.Client{Timeout: 20 * time.Second}}
	waitForReady(t, client)

	owner := login(t, client, devicesOwnerPhone)
	worker := login(t, client, devicesWorkerPhone)

	// Re-running the suite against a stack that is already seeded must not
	// fail on the invitation alone, so an existing membership is accepted.
	status, body, _ := client.requestJSON(t, http.MethodPost, "/api/v1/project-invites", owner.accessToken, map[string]any{
		"project_id": devicesProject, "phone": devicesWorkerPhone, "role": "worker",
	})
	switch status {
	case http.StatusCreated:
		acceptIncomingInvite(t, client, worker, devicesProject)
	case http.StatusConflict:
		t.Logf("worker is already a member of %s, reusing it", devicesProject)
	default:
		assertStatus(t, status, body, http.StatusCreated)
	}

	registerDevice(t, client, owner, androidInstallation, "android")
	registerDevice(t, client, owner, iPhoneInstallation, "ios")
	registerDevice(t, client, worker, workerInstallation, "android")

	// Every test below starts from a clean slate, including whichever devices
	// an earlier one killed off.
	t.Cleanup(func() { clearFakeFCMUnregistered(t, fcmURL) })

	t.Run("an expense reaches both the Android phone and the iPhone", func(t *testing.T) {
		clearFakeFCM(t, fcmURL)
		createNamedCostItem(t, client, worker, devicesProject, "Профлист", 31000)

		messages := waitForFakeFCM(t, fcmURL, 2)
		assertPushRecipients(t, messages, []string{androidInstallation, iPhoneInstallation})
		for _, message := range messages {
			if message.Token != "" {
				t.Errorf("message addressed token %q; the app registers installation IDs", message.Token)
			}
			// Without these two blocks the message still sends, but it arrives
			// at normal priority: on a locked iPhone that can mean minutes.
			if message.Android == nil || message.Android.Priority != "HIGH" {
				t.Errorf("android config = %+v, want priority HIGH", message.Android)
			}
			if message.APNS == nil || message.APNS.Headers["apns-priority"] != "10" {
				t.Errorf("apns config = %+v, want apns-priority 10", message.APNS)
			}
			if message.Notification.Title != "Новый расход" {
				t.Errorf("push title = %q, want %q", message.Notification.Title, "Новый расход")
			}
		}
	})

	t.Run("a phone that removed the app is forgotten, its owner's other phone is not", func(t *testing.T) {
		// FCM answers UNREGISTERED once an app is uninstalled or its data
		// cleared. The API is expected to drop that installation.
		markFakeFCMUnregistered(t, fcmURL, iPhoneInstallation)
		clearFakeFCM(t, fcmURL)
		createNamedCostItem(t, client, worker, devicesProject, "Шифер", 7400)

		messages := waitForFakeFCM(t, fcmURL, 1)
		assertPushRecipients(t, messages, []string{androidInstallation})

		// Revive the iPhone at FCM. If the API still held the installation it
		// would be delivered to again; exactly one message proves it was
		// dropped rather than merely failing every time.
		clearFakeFCMUnregistered(t, fcmURL)
		clearFakeFCM(t, fcmURL)
		createNamedCostItem(t, client, worker, devicesProject, "Гвозди", 1900)
		messages = waitForFakeFCM(t, fcmURL, 1)
		assertPushRecipients(t, messages, []string{androidInstallation})
	})

	t.Run("a phone handed to a colleague stops notifying its previous owner", func(t *testing.T) {
		// The same installation signing in under another account must move,
		// not be duplicated: otherwise the previous owner keeps seeing a
		// project they were removed from.
		registerDevice(t, client, worker, androidInstallation, "android")
		t.Cleanup(func() { registerDevice(t, client, owner, androidInstallation, "android") })

		clearFakeFCM(t, fcmURL)
		createNamedCostItem(t, client, worker, devicesProject, "Шпатлёвка", 5600)

		// Both of the worker's installations are the author's now, and the
		// owner has no live device left, so nobody is notified. Give the API
		// the same window the other checks use before calling it quiet.
		time.Sleep(3 * time.Second)
		if messages := readFakeFCM(t, fcmURL); len(messages) != 0 {
			t.Fatalf("got %d push notifications for an expense the author's own devices cover: %+v", len(messages), messages)
		}
	})
}

func registerDevice(t *testing.T, client *apiClient, user session, installationID, platform string) {
	t.Helper()
	status, body, _ := client.requestJSON(t, http.MethodPost, "/api/v1/push-tokens", user.accessToken, map[string]string{
		"installation_id": installationID, "target_type": "fid", "platform": platform,
	})
	assertStatus(t, status, body, http.StatusNoContent)
}

func postFakeFCM(t *testing.T, endpoint string, payload any) (int, string) {
	t.Helper()
	response, err := http.Post(endpoint, "application/json", strings.NewReader(string(mustMarshal(t, payload))))
	if err != nil {
		t.Fatalf("post %s: %v", endpoint, err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 8<<10))
	return response.StatusCode, string(body)
}

func markFakeFCMUnregistered(t *testing.T, fcmURL, target string) {
	t.Helper()
	status, body := postFakeFCM(t, fcmURL+"/unregistered", map[string]any{"targets": []string{target}})
	if status != http.StatusOK {
		t.Fatalf("mark %s unregistered: %d %s", target, status, body)
	}
}

func clearFakeFCMUnregistered(t *testing.T, fcmURL string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, fcmURL+"/unregistered", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("clear fake FCM unregistered targets: %v", err)
	}
	response.Body.Close()
}
