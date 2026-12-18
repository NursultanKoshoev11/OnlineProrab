import 'dart:async';

import 'package:firebase_core/firebase_core.dart';
import 'package:firebase_messaging/firebase_messaging.dart';
import 'package:flutter/foundation.dart';
import 'package:online_prorab/firebase_options.dart';
import 'package:online_prorab/services/api_client.dart';
import 'package:shared_preferences/shared_preferences.dart';

@pragma('vm:entry-point')
Future<void> firebaseMessagingBackgroundHandler(RemoteMessage message) async {
  // The OS displays notification payloads while the app is backgrounded. We
  // only initialize Firebase here so data-only messages can be handled safely
  // by a future background action without touching UI state.
  await Firebase.initializeApp(options: DefaultFirebaseOptions.currentPlatform);
}

class PushNotificationService {
  PushNotificationService({required ApiClient apiClient, this.disabled = false})
    : _apiClient = apiClient;

  final ApiClient _apiClient;
  final bool disabled;
  StreamSubscription<String>? _registrationSubscription;
  StreamSubscription<RemoteMessage>? _messageSubscription;
  StreamSubscription<RemoteMessage>? _openedSubscription;
  final _opened = StreamController<Map<String, String>>.broadcast();

  /// Payloads of notifications the user tapped. Screens listen to this to
  /// refresh themselves: a tapped invitation used to lead to a project list
  /// that still showed nothing until the app was restarted.
  Stream<Map<String, String>> get openedNotifications => _opened.stream;
  String? _installationId;
  bool _initialized = false;
  bool _initializing = false;
  bool _sessionActive = false;
  int _registrationGeneration = 0;

  Future<void> initializeForSession() async {
    if (disabled || kIsWeb) return;
    _sessionActive = true;
    if (_initializing) return;
    if (defaultTargetPlatform != TargetPlatform.android &&
        defaultTargetPlatform != TargetPlatform.iOS) {
      return;
    }

    _initializing = true;
    try {
      final firstInitialization = !_initialized;
      if (firstInitialization) {
        if (Firebase.apps.isEmpty) {
          await Firebase.initializeApp(
            options: DefaultFirebaseOptions.currentPlatform,
          );
        }
      }
      final messaging = FirebaseMessaging.instance;
      if (firstInitialization) {
        FirebaseMessaging.onBackgroundMessage(
          firebaseMessagingBackgroundHandler,
        );

        // Listen before requesting permission or registering. On iOS Firebase
        // can emit the FID as APNs registration completes.
        _registrationSubscription = messaging.onRegistered.listen(
          _registerRegistration,
        );

        await messaging.requestPermission(
          alert: true,
          badge: true,
          sound: true,
          provisional: false,
        );
        await messaging.setForegroundNotificationPresentationOptions(
          alert: true,
          badge: true,
          sound: true,
        );
        _messageSubscription = FirebaseMessaging.onMessage.listen((_) {
          // The SSE stream refreshes the open workspace immediately.
        });
        _openedSubscription = FirebaseMessaging.onMessageOpenedApp.listen(
          _publishOpened,
        );
        final initial = await messaging.getInitialMessage();
        if (initial != null) _publishOpened(initial);
        _initialized = true;
      }

      // register() emits the current FID every time. Rebind it after every
      // authenticated session so server-side delivery recovers after an API
      // outage and follows account changes on a shared device.
      await _registerWithRetry(messaging, waitForAPNs: firstInitialization);
    } catch (error, stackTrace) {
      // Push is additive: a Firebase/permission failure must not block login.
      debugPrint('STROY push initialization failed: $error');
      debugPrintStack(stackTrace: stackTrace);
      if (!_initialized) {
        await _registrationSubscription?.cancel();
        _registrationSubscription = null;
        await _messageSubscription?.cancel();
        _messageSubscription = null;
        await _openedSubscription?.cancel();
        _openedSubscription = null;
      }
    } finally {
      _initializing = false;
    }
  }

  void _publishOpened(RemoteMessage message) {
    if (_opened.isClosed) return;
    _opened.add(
      message.data.map((key, value) => MapEntry(key, value?.toString() ?? '')),
    );
  }

  /// Tells the server to stop sending to this device.
  ///
  /// The id is read back from disk when this launch never saw it — push
  /// initialization may have failed, permission may have been refused, or the
  /// user may sign out before Firebase answers with the installation id. Giving
  /// up in those cases left a registration from an earlier launch in place, and
  /// a shared site tablet kept receiving an account's notifications after that
  /// account had signed out.
  Future<void> unregisterForSession() async {
    _sessionActive = false;
    _registrationGeneration++;
    var installationId = _installationId?.trim() ?? '';
    if (installationId.isEmpty) {
      installationId = (await _loadStoredInstallationId())?.trim() ?? '';
    }
    if (installationId.isEmpty) return;
    try {
      await _apiClient.unregisterPushInstallationId(installationId);
      await _forgetStoredInstallationId();
    } catch (_) {
      // Logout and account deletion must continue when push cleanup is down.
      // The id stays on disk so the next sign-out can retry it.
    }
  }

  Future<String?> _loadStoredInstallationId() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      return prefs.getString(_installationIdKey);
    } catch (_) {
      return null;
    }
  }

  Future<void> _storeInstallationId(String value) async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(_installationIdKey, value);
    } catch (_) {
      // Only a fallback for sign-out; the in-memory id covers this launch.
    }
  }

  Future<void> _forgetStoredInstallationId() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.remove(_installationIdKey);
    } catch (_) {
      // Keeping a stale id only costs one redundant unregister call.
    }
  }

  static const _installationIdKey = 'push_installation_id';

  Future<void> _registerWithRetry(
    FirebaseMessaging messaging, {
    required bool waitForAPNs,
  }) async {
    if (waitForAPNs && defaultTargetPlatform == TargetPlatform.iOS) {
      // Firebase Messaging exposes no APNs-token stream. Polling for a short
      // bounded window avoids the first-launch race without delaying login
      // indefinitely when APNs is unavailable or permission is denied.
      for (var attempt = 0; attempt < 20; attempt++) {
        try {
          final apnsToken = await messaging.getAPNSToken();
          if (apnsToken != null && apnsToken.isNotEmpty) break;
        } catch (_) {
          // register() below will surface the actionable provider error.
          break;
        }
        await Future<void>.delayed(const Duration(milliseconds: 500));
      }
    }

    Object? lastError;
    StackTrace? lastStackTrace;
    for (var attempt = 0; attempt < 3; attempt++) {
      try {
        await messaging.register();
        return;
      } catch (error, stackTrace) {
        lastError = error;
        lastStackTrace = stackTrace;
        if (attempt < 2) {
          await Future<void>.delayed(const Duration(seconds: 1));
        }
      }
    }

    Error.throwWithStackTrace(lastError!, lastStackTrace!);
  }

  Future<void> _registerRegistration(String registrationId) async {
    final value = registrationId.trim();
    if (!_sessionActive || value.isEmpty) return;
    final generation = ++_registrationGeneration;
    _installationId = value;
    // Remembered so signing out can unregister even when a later launch never
    // reaches the registration callback.
    await _storeInstallationId(value);
    final platform = defaultTargetPlatform == TargetPlatform.iOS
        ? 'ios'
        : 'android';
    // Firebase can register successfully while the API is briefly offline.
    // A newer FID or sign-out invalidates pending attempts.
    for (final delay in [0, 2, 8, 30]) {
      if (delay > 0) await Future<void>.delayed(Duration(seconds: delay));
      if (!_sessionActive || generation != _registrationGeneration) return;
      try {
        await _apiClient.registerPushInstallationId(value, platform);
        return;
      } catch (_) {
        if (delay == 30) {
          debugPrint('STROY push registration deferred ($platform)');
        }
      }
    }
  }

  Future<void> dispose() async {
    _sessionActive = false;
    _registrationGeneration++;
    await _registrationSubscription?.cancel();
    await _messageSubscription?.cancel();
    await _openedSubscription?.cancel();
    await _opened.close();
  }
}
