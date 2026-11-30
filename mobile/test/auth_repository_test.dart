import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:online_prorab/services/api_client.dart';
import 'package:online_prorab/services/auth_repository.dart';
import 'package:online_prorab/services/session_store.dart';

class MemorySecureStore implements SecureKeyValueStore {
  final Map<String, String> values = {};

  @override
  Future<String?> read(String key) async => values[key];

  @override
  Future<void> write(String key, String value) async {
    values[key] = value;
  }

  @override
  Future<void> delete(String key) async {
    values.remove(key);
  }
}

void main() {
  test('AuthRepository verifies code and creates refresh session', () async {
    final apiClient = ApiClient(
      httpClient: MockClient((request) async {
        if (request.url.path == '/api/v1/auth/sms/verify') {
          return http.Response(jsonEncode({'access_token': 'token-123'}), 200);
        }
        if (request.url.path == '/api/v1/auth/session') {
          expect(request.headers['Authorization'], 'Bearer token-123');
          return http.Response(
            jsonEncode({
              'access_token': 'session-token-123',
              'refresh_token': 'refresh-123',
            }),
            201,
          );
        }
        return http.Response(jsonEncode({'error': 'not found'}), 404);
      }),
    );
    final storage = MemorySecureStore();
    final sessionStore = SessionStore(storage: storage);
    final repository = AuthRepository(
      apiClient: apiClient,
      sessionStore: sessionStore,
    );

    final session = await repository.verifyCode('+996700000000', '123456');

    expect(session.phone, '+996700000000');
    expect(session.accessToken, 'session-token-123');
    expect(session.refreshToken, 'refresh-123');
    expect(apiClient.accessToken, 'session-token-123');
    expect(apiClient.refreshToken, 'refresh-123');

    final restored = await SessionStore(storage: storage).load();
    expect(restored, isNotNull);
    expect(restored!.accessToken, 'session-token-123');
    expect(restored.refreshToken, 'refresh-123');
  });

  test(
    'AuthRepository clears partial tokens when refresh session fails',
    () async {
      final apiClient = ApiClient(
        httpClient: MockClient((request) async {
          if (request.url.path == '/api/v1/auth/sms/verify') {
            return http.Response(
              jsonEncode({'access_token': 'token-123'}),
              200,
            );
          }
          return http.Response(
            jsonEncode({'error': 'session unavailable'}),
            503,
          );
        }),
      );
      final repository = AuthRepository(
        apiClient: apiClient,
        sessionStore: SessionStore(storage: MemorySecureStore()),
      );

      await expectLater(
        repository.verifyCode('+996700000000', '123456'),
        throwsA(isA<ApiException>()),
      );
      expect(apiClient.accessToken, isNull);
      expect(apiClient.refreshToken, isNull);
      await repository.dispose();
    },
  );

  test(
    'AuthRepository exposes development SMS code when backend returns it',
    () async {
      final apiClient = ApiClient(
        httpClient: MockClient((request) async {
          expect(request.url.path, '/api/v1/auth/sms/request');
          return http.Response(
            jsonEncode({'status': 'code_sent', 'dev_code': '123456'}),
            202,
          );
        }),
      );
      final repository = AuthRepository(
        apiClient: apiClient,
        sessionStore: SessionStore(storage: MemorySecureStore()),
      );

      expect(await repository.requestCode('+996700000000'), '123456');
      await repository.dispose();
    },
  );

  test(
    'AuthRepository returns no development code in production response',
    () async {
      final apiClient = ApiClient(
        httpClient: MockClient((request) async {
          return http.Response(jsonEncode({'status': 'code_sent'}), 202);
        }),
      );
      final repository = AuthRepository(
        apiClient: apiClient,
        sessionStore: SessionStore(storage: MemorySecureStore()),
      );

      expect(await repository.requestCode('+996700000000'), isNull);
      await repository.dispose();
    },
  );

  test('AuthRepository restores saved access and refresh tokens', () async {
    final store = SessionStore(storage: MemorySecureStore());
    await store.save(
      const SessionData(
        phone: '+996700000000',
        accessToken: 'token-abc',
        refreshToken: 'refresh-abc',
      ),
    );

    final apiClient = ApiClient(
      httpClient: MockClient((request) async => http.Response('{}', 200)),
    );
    final repository = AuthRepository(
      apiClient: apiClient,
      sessionStore: store,
    );

    final session = await repository.loadSession();

    expect(session, isNotNull);
    expect(apiClient.accessToken, 'token-abc');
    expect(apiClient.refreshToken, 'refresh-abc');
  });

  test(
    'AuthRepository signOut revokes session and clears secure storage',
    () async {
      var pushInstallationRemoved = false;
      final store = SessionStore(storage: MemorySecureStore());
      await store.save(
        const SessionData(
          phone: '+996700000000',
          accessToken: 'token-abc',
          refreshToken: 'refresh-abc',
        ),
      );
      final apiClient = ApiClient(
        httpClient: MockClient((request) async {
          expect(pushInstallationRemoved, isTrue);
          expect(request.url.path, '/api/v1/auth/session/logout');
          expect(request.headers['Authorization'], 'Bearer token-abc');
          return http.Response(jsonEncode({'status': 'logged_out'}), 200);
        }),
      )..setTokens(accessToken: 'token-abc', refreshToken: 'refresh-abc');
      final repository = AuthRepository(
        apiClient: apiClient,
        sessionStore: store,
        unregisterPushInstallation: () async {
          pushInstallationRemoved = true;
        },
      );
      await repository.loadSession();

      await repository.signOut();

      expect(apiClient.accessToken, isNull);
      expect(apiClient.refreshToken, isNull);
      expect(await store.load(), isNull);
      expect(pushInstallationRemoved, isTrue);
    },
  );

  test('401 refreshes tokens and retries request once', () async {
    var projectRequests = 0;
    final storage = MemorySecureStore();
    final store = SessionStore(storage: storage);
    await store.save(
      const SessionData(
        phone: '+996700000000',
        accessToken: 'expired-access',
        refreshToken: 'refresh-old',
      ),
    );
    final apiClient = ApiClient(
      httpClient: MockClient((request) async {
        if (request.url.path == '/api/v1/projects') {
          projectRequests++;
          if (projectRequests == 1) {
            expect(request.headers['Authorization'], 'Bearer expired-access');
            return http.Response(jsonEncode({'error': 'invalid token'}), 401);
          }
          expect(request.headers['Authorization'], 'Bearer access-new');
          return http.Response(jsonEncode([]), 200);
        }
        if (request.url.path == '/api/v1/auth/session/refresh') {
          return http.Response(
            jsonEncode({
              'access_token': 'access-new',
              'refresh_token': 'refresh-new',
            }),
            200,
          );
        }
        return http.Response(jsonEncode({'error': 'not found'}), 404);
      }),
    );
    final repository = AuthRepository(
      apiClient: apiClient,
      sessionStore: store,
    );
    await repository.loadSession();

    final projects = await apiClient.listProjects();

    expect(projects, isEmpty);
    expect(projectRequests, 2);
    expect(apiClient.accessToken, 'access-new');
    expect(apiClient.refreshToken, 'refresh-new');
    final saved = await store.load();
    expect(saved!.accessToken, 'access-new');
    expect(saved.refreshToken, 'refresh-new');
  });

  test(
    'AuthRepository throws AuthException when access token is missing',
    () async {
      final apiClient = ApiClient(
        httpClient: MockClient((request) async {
          return http.Response(jsonEncode({'ok': true}), 200);
        }),
      );
      final repository = AuthRepository(
        apiClient: apiClient,
        sessionStore: SessionStore(storage: MemorySecureStore()),
      );

      expect(
        () => repository.verifyCode('+996700000000', '123456'),
        throwsA(isA<AuthException>()),
      );
    },
  );

  test('AuthRepository notifies the auth gate when refresh fails', () async {
    final storage = MemorySecureStore();
    final store = SessionStore(storage: storage);
    await store.save(
      const SessionData(
        phone: '+996700000000',
        accessToken: 'expired-access',
        refreshToken: 'expired-refresh',
      ),
    );
    final apiClient = ApiClient(
      httpClient: MockClient((request) async {
        if (request.url.path == '/api/v1/projects') {
          return http.Response(jsonEncode({'error': 'invalid token'}), 401);
        }
        if (request.url.path == '/api/v1/auth/session/refresh') {
          return http.Response(jsonEncode({'error': 'expired session'}), 401);
        }
        return http.Response(jsonEncode({'error': 'not found'}), 404);
      }),
    );
    final repository = AuthRepository(
      apiClient: apiClient,
      sessionStore: store,
    );
    await repository.loadSession();
    final expired = repository.sessionExpired.first;

    await expectLater(apiClient.listProjects(), throwsA(isA<ApiException>()));
    await expired;
    expect(await store.load(), isNull);
    expect(apiClient.accessToken, isNull);
    expect(apiClient.refreshToken, isNull);
    await repository.dispose();
  });

  for (final failure in <String, Future<http.Response> Function()>{
    'network error': () async => throw http.ClientException('offline'),
    'server error': () async =>
        http.Response(jsonEncode({'error': 'unavailable'}), 503),
    'rate limit': () async =>
        http.Response(jsonEncode({'error': 'too many requests'}), 429),
  }.entries) {
    test('refresh ${failure.key} keeps the stored session', () async {
      final store = SessionStore(storage: MemorySecureStore());
      await store.save(
        const SessionData(
          phone: '+996700000000',
          accessToken: 'expired-access',
          refreshToken: 'refresh-keep',
        ),
      );
      final apiClient = ApiClient(
        httpClient: MockClient((request) async {
          if (request.url.path == '/api/v1/projects') {
            return http.Response(jsonEncode({'error': 'invalid token'}), 401);
          }
          if (request.url.path == '/api/v1/auth/session/refresh') {
            return failure.value();
          }
          return http.Response(jsonEncode({'error': 'not found'}), 404);
        }),
      );
      final repository = AuthRepository(
        apiClient: apiClient,
        sessionStore: store,
      );
      await repository.loadSession();
      var expiredCount = 0;
      final subscription = repository.sessionExpired.listen(
        (_) => expiredCount++,
      );

      await expectLater(apiClient.listProjects(), throwsA(isA<ApiException>()));
      await Future<void>.delayed(Duration.zero);

      expect(expiredCount, 0);
      expect(apiClient.refreshToken, 'refresh-keep');
      final saved = await store.load();
      expect(saved?.refreshToken, 'refresh-keep');
      await subscription.cancel();
      await repository.dispose();
    });
  }

  test('401 after a concurrent rotation retries without refreshing', () async {
    var refreshCalls = 0;
    final apiClient = ApiClient(
      httpClient: MockClient((request) async {
        if (request.url.path == '/api/v1/auth/session/refresh') {
          refreshCalls++;
          return http.Response(jsonEncode({'error': 'reused'}), 401);
        }
        if (request.url.path == '/api/v1/projects') {
          if (request.headers['Authorization'] == 'Bearer access-old') {
            return http.Response(jsonEncode({'error': 'invalid token'}), 401);
          }
          return http.Response(jsonEncode([]), 200);
        }
        return http.Response(jsonEncode({'error': 'not found'}), 404);
      }),
    )..setTokens(accessToken: 'access-old', refreshToken: 'refresh-old');

    // Simulate another request rotating the tokens while this one is in
    // flight: the 401 arrives after the access token already changed.
    final pending = apiClient.listProjects();
    apiClient.setTokens(accessToken: 'access-new', refreshToken: 'refresh-new');

    expect(await pending, isEmpty);
    expect(refreshCalls, 0);
    expect(apiClient.refreshToken, 'refresh-new');
  });

  test(
    'a lost session exchange is retried instead of burning the code',
    () async {
      var sessionCalls = 0;
      var verifyCalls = 0;
      final apiClient = ApiClient(
        retryBackoff: Duration.zero,
        httpClient: MockClient((request) async {
          if (request.url.path == '/api/v1/auth/sms/verify') {
            verifyCalls++;
            return http.Response(
              jsonEncode({'access_token': 'bootstrap-1'}),
              200,
            );
          }
          if (request.url.path == '/api/v1/auth/session') {
            sessionCalls++;
            if (sessionCalls == 1) {
              return http.Response(jsonEncode({'error': 'busy'}), 503);
            }
            return http.Response(
              jsonEncode({
                'access_token': 'session-1',
                'refresh_token': 'refresh-1',
              }),
              201,
            );
          }
          return http.Response(jsonEncode({'error': 'not found'}), 404);
        }),
      );
      final repository = AuthRepository(
        apiClient: apiClient,
        sessionStore: SessionStore(storage: MemorySecureStore()),
      );

      final session = await repository.verifyCode('+996700000000', '123456');

      expect(session.refreshToken, 'refresh-1');
      expect(sessionCalls, 2);
      // The code was verified once; the retry spent the bootstrap token only.
      expect(verifyCalls, 1);
    },
  );

  test('a failed session exchange resumes without a new code', () async {
    var sessionCalls = 0;
    var verifyCalls = 0;
    final apiClient = ApiClient(
      retryBackoff: Duration.zero,
      httpClient: MockClient((request) async {
        if (request.url.path == '/api/v1/auth/sms/verify') {
          verifyCalls++;
          return http.Response(
            jsonEncode({'access_token': 'bootstrap-2'}),
            200,
          );
        }
        if (request.url.path == '/api/v1/auth/session') {
          sessionCalls++;
          if (sessionCalls <= 3) {
            return http.Response(jsonEncode({'error': 'gateway'}), 502);
          }
          expect(request.headers['Authorization'], 'Bearer bootstrap-2');
          return http.Response(
            jsonEncode({
              'access_token': 'session-2',
              'refresh_token': 'refresh-2',
            }),
            201,
          );
        }
        return http.Response(jsonEncode({'error': 'not found'}), 404);
      }),
    );
    final repository = AuthRepository(
      apiClient: apiClient,
      sessionStore: SessionStore(storage: MemorySecureStore()),
    );

    // Three attempts fail, so the first login attempt gives up.
    await expectLater(
      repository.verifyCode('+996700000000', '123456'),
      throwsA(isA<ApiException>()),
    );
    expect(verifyCalls, 1);

    // Pressing "Войти" again must not spend the already-consumed code: the
    // bootstrap token is still alive and finishes the login.
    final session = await repository.verifyCode('+996700000000', '123456');

    expect(session.refreshToken, 'refresh-2');
    expect(verifyCalls, 1);
  });

  test('a new code starts the login over', () async {
    var verifyCalls = 0;
    final apiClient = ApiClient(
      retryBackoff: Duration.zero,
      httpClient: MockClient((request) async {
        if (request.url.path == '/api/v1/auth/sms/request') {
          return http.Response(jsonEncode(<String, Object?>{}), 200);
        }
        if (request.url.path == '/api/v1/auth/sms/verify') {
          verifyCalls++;
          return http.Response(
            jsonEncode({'access_token': 'bootstrap-$verifyCalls'}),
            200,
          );
        }
        if (request.url.path == '/api/v1/auth/session') {
          if (verifyCalls < 2) {
            return http.Response(jsonEncode({'error': 'busy'}), 503);
          }
          expect(request.headers['Authorization'], 'Bearer bootstrap-2');
          return http.Response(
            jsonEncode({
              'access_token': 'session-3',
              'refresh_token': 'refresh-3',
            }),
            201,
          );
        }
        return http.Response(jsonEncode({'error': 'not found'}), 404);
      }),
    );
    final repository = AuthRepository(
      apiClient: apiClient,
      sessionStore: SessionStore(storage: MemorySecureStore()),
    );

    await expectLater(
      repository.verifyCode('+996700000000', '111111'),
      throwsA(isA<ApiException>()),
    );
    await repository.requestCode('+996700000000');
    final session = await repository.verifyCode('+996700000000', '222222');

    expect(session.refreshToken, 'refresh-3');
    // The kept token belonged to the previous code and must not be reused.
    expect(verifyCalls, 2);
  });

  test(
    'a transient refresh failure is retried, not treated as logout',
    () async {
      var refreshCalls = 0;
      final apiClient = ApiClient(
        retryBackoff: Duration.zero,
        httpClient: MockClient((request) async {
          if (request.url.path == '/api/v1/auth/session/refresh') {
            refreshCalls++;
            if (refreshCalls == 1) {
              return http.Response(jsonEncode({'error': 'gateway'}), 502);
            }
            return http.Response(
              jsonEncode({
                'access_token': 'access-fresh',
                'refresh_token': 'refresh-fresh',
              }),
              200,
            );
          }
          if (request.url.path == '/api/v1/projects') {
            if (request.headers['Authorization'] == 'Bearer access-stale') {
              return http.Response(jsonEncode({'error': 'expired'}), 401);
            }
            return http.Response(jsonEncode([]), 200);
          }
          return http.Response(jsonEncode({'error': 'not found'}), 404);
        }),
      )..setTokens(accessToken: 'access-stale', refreshToken: 'refresh-stale');

      expect(await apiClient.listProjects(), isEmpty);
      expect(refreshCalls, 2);
      expect(apiClient.refreshToken, 'refresh-fresh');
    },
  );
}
