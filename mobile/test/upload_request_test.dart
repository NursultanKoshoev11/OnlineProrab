import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:online_prorab/services/api_client.dart';
import 'package:online_prorab/services/upload_request.dart';

void main() {
  test('a retried form sends the same key for a project or expense', () async {
    final keys = <String>[];
    final client = ApiClient(
      httpClient: MockClient((request) async {
        keys.add(request.headers['Idempotency-Key']!);
        return http.Response('{"id":"id"}', 201);
      }),
    );
    addTearDown(client.httpClient.close);
    final project = newWriteKey();
    final expense = newWriteKey();
    for (var i = 0; i < 2; i++) {
      await client.createProject(
        'Demo',
        'Bishkek',
        startDate: '2026-12-01',
        requestKey: project,
      );
      await client.createCostItem(
        projectId: 'id',
        title: 'Cement',
        amount: 100,
        spentAt: '2026-12-01',
        requestKey: expense,
      );
    }
    expect(keys, [project, expense, project, expense]);
  });
  test(
    'one key per selection, upload progress and retry after a lost response',
    () async {
      final dir = await Directory.systemTemp.createTemp('stroy-upload-');
      addTearDown(() => dir.delete(recursive: true));
      final file = File('${dir.path}/test.pdf');
      await file.writeAsBytes(List.filled(256 * 1024, 65));
      final keys = <String>[];
      final progress = <int>[];
      final client = ApiClient(
        httpClient: MockClient((request) async {
          expect(request.url.path, '/api/v1/files/upload');
          expect(request.bodyBytes.length, greaterThan(256 * 1024));
          keys.add(request.headers['Idempotency-Key']!);
          if (keys.length == 1) {
            return http.Response('{"error":"unavailable"}', 503);
          }
          return http.Response('{"id":"original"}', 201);
        }),
      );
      addTearDown(client.httpClient.close);
      final key = newWriteKey();
      Future<Map<String, dynamic>> upload(String selection) =>
          client.uploadProjectFile(
            projectId: 'project',
            kind: 'receipt',
            filePath: file.path,
            fileName: 'test.pdf',
            uploadKey: selection,
            onProgress: progress.add,
          );

      await expectLater(upload(key), throwsA(isA<ApiException>()));
      expect(progress.last, 100);
      expect(progress, orderedEquals(progress.toSet().toList()..sort()));
      expect(progress.length, greaterThan(1));
      expect((await upload(key))['id'], 'original');
      await upload(newWriteKey());
      expect(keys.take(2), [key, key]);
      expect(keys.last, isNot(key));
      expect(key, matches(RegExp(r'^[a-f0-9]{32}$')));
    },
  );
}
