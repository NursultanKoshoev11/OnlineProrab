import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:online_prorab/services/app_update_check.dart';

AppUpdateCheck _check(
  String installedVersion,
  Future<http.Response> Function(http.Request) handler,
) {
  return AppUpdateCheck(
    installedVersion: installedVersion,
    httpClient: MockClient(handler),
    apiBaseUrl: 'https://api.example.test',
  );
}

Future<http.Response> Function(http.Request) _serves(String body) {
  return (request) async {
    expect(request.url.path, '/api/v1/app/version');
    return http.Response(
      body,
      200,
      headers: {'content-type': 'application/json'},
    );
  };
}

void main() {
  group('compareAppVersions', () {
    test('orders releases by number, not as text', () {
      expect(compareAppVersions('1.0.8', '1.0.7'), 1);
      expect(compareAppVersions('1.0.7', '1.0.8'), -1);
      expect(compareAppVersions('1.0.8', '1.0.8'), 0);
      // The case a string comparison gets wrong.
      expect(compareAppVersions('1.0.10', '1.0.9'), 1);
      expect(compareAppVersions('1.10.0', '1.9.9'), 1);
      expect(compareAppVersions('2.0.0', '1.99.99'), 1);
    });

    test('treats a missing part as zero and ignores the build suffix', () {
      expect(compareAppVersions('1.1', '1.1.0'), 0);
      expect(compareAppVersions('1.1.1', '1.1'), 1);
      expect(compareAppVersions('1.0.8+527', '1.0.8'), 0);
      expect(compareAppVersions('1.0.8+1', '1.0.8+999'), 0);
    });

    test('refuses what it cannot read, so a typo lets people in', () {
      expect(compareAppVersions('', '1.0.8'), isNull);
      expect(compareAppVersions('latest', '1.0.8'), isNull);
      expect(compareAppVersions('1.0.x', '1.0.8'), isNull);
      expect(compareAppVersions('1.0.0.0.1', '1.0.8'), isNull);
    });
  });

  group('AppUpdateCheck', () {
    test('asks for an update when the build is older than the floor', () async {
      final check = _check('1.0.7', _serves('{"minimum_supported":"1.0.8"}'));
      expect(await check.updateRequired(), isTrue);
    });

    test('says nothing when the build is current or newer', () async {
      expect(
        await _check(
          '1.0.8',
          _serves('{"minimum_supported":"1.0.8"}'),
        ).updateRequired(),
        isFalse,
      );
      expect(
        await _check(
          '1.1.0',
          _serves('{"minimum_supported":"1.0.8"}'),
        ).updateRequired(),
        isFalse,
      );
    });

    test('an empty floor retires nothing', () async {
      expect(
        await _check(
          '1.0.1',
          _serves('{"minimum_supported":""}'),
        ).updateRequired(),
        isFalse,
      );
      expect(await _check('1.0.1', _serves('{}')).updateRequired(), isFalse);
    });

    // Every one of these must let the person in. The update screen takes the
    // whole app away, so only a clear answer from the server may raise it.
    test(
      'fails open when the server cannot be reached or understood',
      () async {
        expect(
          await _check(
            '1.0.1',
            (request) async => http.Response('', 500),
          ).updateRequired(),
          isFalse,
        );
        expect(
          await _check(
            '1.0.1',
            (request) async => http.Response('not json', 200),
          ).updateRequired(),
          isFalse,
        );
        expect(
          await _check(
            '1.0.1',
            _serves('{"minimum_supported":"latest"}'),
          ).updateRequired(),
          isFalse,
        );
        expect(await _check('1.0.1', _serves('[]')).updateRequired(), isFalse);
        expect(
          await _check(
            '1.0.1',
            (request) async => throw Exception('offline'),
          ).updateRequired(),
          isFalse,
        );
      },
    );

    test(
      'gives up rather than hanging on a server that never answers',
      () async {
        final check = AppUpdateCheck(
          installedVersion: '1.0.1',
          apiBaseUrl: 'https://api.example.test',
          timeout: const Duration(milliseconds: 50),
          httpClient: MockClient((request) async {
            await Future<void>.delayed(const Duration(seconds: 5));
            return http.Response('{"minimum_supported":"9.9.9"}', 200);
          }),
        );
        expect(await check.updateRequired(), isFalse);
      },
    );
  });
}
