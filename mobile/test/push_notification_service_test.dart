// The app's half of notifications. The server's half is covered by the API
// E2E suite, which sends through a fake FCM and checks every device of a
// member gets the message; what is checked here is the decisions this service
// makes on the phone.
//
// Signing out is the part with history: a site tablet handed between people
// kept receiving an account's notifications after that account had signed
// out, because the installation id was only ever held in memory and a sign-out
// that could not read it gave up. Those paths are the bulk of this file.
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:online_prorab/services/api_client.dart';
import 'package:online_prorab/services/push_notification_service.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// The key the service stores the installation id under.
const _storedIdKey = 'push_installation_id';

void main() {
  // SharedPreferences talks over a platform channel even when mocked.
  TestWidgetsFlutterBinding.ensureInitialized();

  /// Collects every request the service makes, so a test can assert on what
  /// was sent and, just as importantly, that nothing was.
  ({ApiClient client, List<http.BaseRequest> requests}) apiRecording({
    int status = 204,
  }) {
    final requests = <http.BaseRequest>[];
    final client = ApiClient(
      httpClient: MockClient((request) async {
        requests.add(request);
        return http.Response('', status);
      }),
    )..setAccessToken('fixture-value');
    return (client: client, requests: requests);
  }

  /// Everything the service reported while [action] ran.
  ///
  /// Firebase is unreachable in a test, so this is what tells a service that
  /// tried and failed apart from one that never tried: without it, a test that
  /// only checks "no request was sent" passes either way.
  Future<List<String>> reportedWhile(Future<void> Function() action) async {
    final lines = <String>[];
    final previous = debugPrint;
    debugPrint = (String? message, {int? wrapWidth}) {
      if (message != null) lines.add(message);
    };
    try {
      await action();
    } finally {
      debugPrint = previous;
    }
    return lines;
  }

  tearDown(() => debugDefaultTargetPlatformOverride = null);

  group('a build with push switched off', () {
    test('never goes near Firebase', () async {
      final api = apiRecording();
      final service = PushNotificationService(
        apiClient: api.client,
        disabled: true,
      );
      addTearDown(service.dispose);

      final reported = await reportedWhile(service.initializeForSession);

      expect(api.requests, isEmpty);
      expect(reported, isEmpty);
    });
  });

  group('a platform that has no push at all', () {
    test('does not try to register', () async {
      // The desktop and web builds have no push, and asking for it there
      // only produces errors in the log of a working app.
      debugDefaultTargetPlatformOverride = TargetPlatform.macOS;
      final api = apiRecording();
      final service = PushNotificationService(apiClient: api.client);
      addTearDown(service.dispose);

      final reported = await reportedWhile(service.initializeForSession);

      expect(api.requests, isEmpty);
      expect(reported, isEmpty);
    });
  });

  group('a phone where Firebase will not start', () {
    test('reports it and lets the sign-in finish', () async {
      // Push is additive to the app. A Firebase, permission or APNs failure
      // must never keep anyone out of their own work, so this has to end
      // normally rather than throw — and say what happened.
      final api = apiRecording();
      final service = PushNotificationService(apiClient: api.client);
      addTearDown(service.dispose);

      final reported = await reportedWhile(service.initializeForSession);

      expect(
        reported.first,
        contains('push initialization failed'),
        reason: 'a failure nobody can see is a failure nobody will fix',
      );
      expect(api.requests, isEmpty);
    });
  });

  group('signing out', () {
    test(
      'says nothing to the server when this device never registered',
      () async {
        SharedPreferences.setMockInitialValues({});
        final api = apiRecording();
        final service = PushNotificationService(apiClient: api.client);
        addTearDown(service.dispose);

        await service.unregisterForSession();

        expect(api.requests, isEmpty);
      },
    );

    test('unregisters the id an earlier launch stored', () async {
      // This is the case that used to be given up on: this launch never
      // reached the registration callback, so the id is only on disk.
      SharedPreferences.setMockInitialValues({
        _storedIdKey: 'Abcdefghijklmnopqrstuv',
      });
      final api = apiRecording();
      final service = PushNotificationService(apiClient: api.client);
      addTearDown(service.dispose);

      await service.unregisterForSession();

      expect(api.requests, hasLength(1));
      final request = api.requests.single as http.Request;
      expect(request.method, 'DELETE');
      expect(request.url.path, '/api/v1/push-tokens');
      final body = jsonDecode(request.body) as Map<String, dynamic>;
      expect(body['installation_id'], 'Abcdefghijklmnopqrstuv');

      final prefs = await SharedPreferences.getInstance();
      expect(
        prefs.getString(_storedIdKey),
        isNull,
        reason: 'a forgotten device must not be unregistered twice',
      );
    });

    test('keeps the id when the server cannot be reached', () async {
      // A sign-out has to finish whatever push cleanup does, but losing the
      // id here is what left a shared tablet notifying its previous user.
      SharedPreferences.setMockInitialValues({
        _storedIdKey: 'Abcdefghijklmnopqrstuv',
      });
      final failing = apiRecording(status: 500);
      final service = PushNotificationService(apiClient: failing.client);
      addTearDown(service.dispose);

      await service.unregisterForSession();

      expect(failing.requests, hasLength(1));
      final prefs = await SharedPreferences.getInstance();
      expect(prefs.getString(_storedIdKey), 'Abcdefghijklmnopqrstuv');

      // The next sign-out, with the server back, finishes the job.
      final working = apiRecording();
      final retry = PushNotificationService(apiClient: working.client);
      addTearDown(retry.dispose);
      await retry.unregisterForSession();

      expect(working.requests, hasLength(1));
      expect(
        (await SharedPreferences.getInstance()).getString(_storedIdKey),
        isNull,
      );
    });

    test('sends the id without the padding it was stored with', () async {
      SharedPreferences.setMockInitialValues({
        _storedIdKey: '  Abcdefghijklmnopqrstuv\n',
      });
      final api = apiRecording();
      final service = PushNotificationService(apiClient: api.client);
      addTearDown(service.dispose);

      await service.unregisterForSession();

      final body =
          jsonDecode((api.requests.single as http.Request).body)
              as Map<String, dynamic>;
      expect(body['installation_id'], 'Abcdefghijklmnopqrstuv');
    });

    test('treats a blank stored id as no id', () async {
      SharedPreferences.setMockInitialValues({_storedIdKey: '   '});
      final api = apiRecording();
      final service = PushNotificationService(apiClient: api.client);
      addTearDown(service.dispose);

      await service.unregisterForSession();

      expect(api.requests, isEmpty);
    });
  });

  group('shutting the service down', () {
    test('closes the stream screens listen to', () async {
      final api = apiRecording();
      final service = PushNotificationService(apiClient: api.client);
      final opened = <Map<String, String>>[];
      final subscription = service.openedNotifications.listen(opened.add);
      addTearDown(subscription.cancel);

      await service.dispose();

      await expectLater(service.openedNotifications, emitsDone);
      expect(opened, isEmpty);
    });
  });
}
