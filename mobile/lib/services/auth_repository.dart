import 'dart:async';

import 'package:online_prorab/services/api_client.dart';
import 'package:online_prorab/services/session_store.dart';

class AuthRepository {
  AuthRepository({
    required ApiClient apiClient,
    required SessionStore sessionStore,
    Future<void> Function()? unregisterPushInstallation,
  }) : _apiClient = apiClient,
       _sessionStore = sessionStore,
       _unregisterPushInstallation = unregisterPushInstallation {
    _apiClient.setSessionHandlers(
      onTokensUpdated: _saveRotatedTokens,
      onSessionExpired: _handleExpiredSession,
    );
  }

  final ApiClient _apiClient;
  final SessionStore _sessionStore;
  final Future<void> Function()? _unregisterPushInstallation;
  final StreamController<void> _sessionExpiredController =
      StreamController<void>.broadcast();
  SessionData? _currentSession;

  Stream<void> get sessionExpired => _sessionExpiredController.stream;

  Future<SessionData?> loadSession() async {
    final session = await _sessionStore.load();
    _currentSession = session;
    if (session != null) {
      _apiClient.setTokens(
        accessToken: session.accessToken,
        refreshToken: session.refreshToken,
      );
    }
    return session;
  }

  Future<String?> requestCode(String phone) async {
    // A new code starts the login over: the half-finished one must not be
    // resumed with a token that belongs to the previous attempt.
    _forgetBootstrapToken();
    final data = await _apiClient.requestSMSCode(phone);
    final devCode = data['dev_code']?.toString().trim();
    return devCode == null || devCode.isEmpty ? null : devCode;
  }

  /// Logging in takes two requests: the SMS code is exchanged for a one-use
  /// bootstrap token, and that token is exchanged for a session. The code is
  /// consumed by the first request, so when the second one fails on a flaky
  /// network the user used to be sent back to a code that no longer works and
  /// had to spend one of their six hourly codes. The bootstrap token is valid
  /// for two minutes, so it is kept instead and the next attempt resumes from
  /// there, with no new code.
  String? _pendingBootstrapToken;
  String? _pendingBootstrapPhone;
  DateTime? _pendingBootstrapUsableUntil;

  /// Server-side the bootstrap token lives two minutes; stop a little earlier
  /// so a token that is about to expire is not preferred over a fresh code.
  static const _bootstrapReuseWindow = Duration(seconds: 100);

  Future<SessionData> verifyCode(String phone, String code) async {
    final resumed = _takeBootstrapToken(phone);
    final String accessToken;
    if (resumed != null) {
      accessToken = resumed;
    } else {
      final data = await _apiClient.verifySMSCode(phone, code);
      accessToken = data['access_token']?.toString() ?? '';
      if (accessToken.isEmpty) {
        throw const AuthException('Сервер не вернул токен доступа');
      }
    }

    _apiClient.setTokens(accessToken: accessToken, refreshToken: null);
    try {
      final tokens = await _apiClient.createRefreshSession();
      final session = SessionData(
        phone: phone,
        accessToken: tokens.accessToken,
        refreshToken: tokens.refreshToken,
      );
      _currentSession = session;
      await _sessionStore.save(session);
      return session;
    } catch (error) {
      if (_isTransientFailure(error)) {
        _pendingBootstrapToken = accessToken;
        _pendingBootstrapPhone = phone;
        _pendingBootstrapUsableUntil = DateTime.now().add(
          _bootstrapReuseWindow,
        );
      } else {
        _forgetBootstrapToken();
      }
      await _clearLocalSession(notify: false);
      rethrow;
    }
  }

  /// Returns the kept bootstrap token once, if it belongs to this number and is
  /// still alive. Taking it clears it: a token the server rejects must not be
  /// retried forever in place of a new code.
  String? _takeBootstrapToken(String phone) {
    final token = _pendingBootstrapToken;
    final usableUntil = _pendingBootstrapUsableUntil;
    final boundPhone = _pendingBootstrapPhone;
    _forgetBootstrapToken();
    if (token == null || token.isEmpty || usableUntil == null) return null;
    if (boundPhone != phone) return null;
    if (DateTime.now().isAfter(usableUntil)) return null;
    return token;
  }

  void _forgetBootstrapToken() {
    _pendingBootstrapToken = null;
    _pendingBootstrapPhone = null;
    _pendingBootstrapUsableUntil = null;
  }

  /// A failure the server may not have seen, or may still answer differently:
  /// worth another attempt with the same token. Anything else is the server's
  /// verdict on the token itself.
  static bool _isTransientFailure(Object error) {
    if (error is! ApiException) return false;
    return error.statusCode == 0 ||
        error.statusCode == 408 ||
        error.statusCode == 429 ||
        error.statusCode >= 500;
  }

  Future<void> signOut() async {
    await _removePushInstallation();
    await _apiClient.logoutSession();
    await _clearLocalSession(notify: false);
  }

  /// Deletes the account and clears the device.
  ///
  /// The push registration is not removed separately: deleting the account
  /// removes its rows, this one among them. Unregistering first was worse than
  /// redundant — a deletion the server refused (it fails closed when the
  /// deletion journal is unavailable) left the account alive with no way to
  /// reach the device, so notifications stopped until the next launch.
  Future<void> deleteAccount() async {
    await _apiClient.deleteAccount();
    await _clearLocalSession(notify: true);
  }

  Future<void> _removePushInstallation() async {
    try {
      await _unregisterPushInstallation?.call();
    } catch (_) {
      // Push cleanup must not prevent account sign-out or deletion.
    }
  }

  Future<void> _handleExpiredSession() async {
    await _clearLocalSession(notify: true);
  }

  Future<void> _saveRotatedTokens(
    String accessToken,
    String refreshToken,
  ) async {
    final current = _currentSession;
    if (current == null) {
      await _clearLocalSession(notify: true);
      return;
    }
    final updated = current.copyWith(
      accessToken: accessToken,
      refreshToken: refreshToken,
    );
    _currentSession = updated;
    await _sessionStore.save(updated);
  }

  Future<void> _clearLocalSession({required bool notify}) async {
    _currentSession = null;
    _apiClient.setTokens(accessToken: null, refreshToken: null);
    await _sessionStore.clear();
    if (notify && !_sessionExpiredController.isClosed) {
      _sessionExpiredController.add(null);
    }
  }

  Future<void> dispose() => _sessionExpiredController.close();
}

class AuthException implements Exception {
  const AuthException(this.message);

  final String message;

  @override
  String toString() => 'AuthException: $message';
}
