import 'dart:async';
import 'dart:convert';

import 'package:http/http.dart' as http;
import 'package:online_prorab/services/api_config.dart';
import 'package:online_prorab/services/demo_mode.dart';
import 'package:online_prorab/services/upload_request.dart';

class ApiClient {
  ApiClient({
    http.Client? httpClient,
    Duration timeout = const Duration(seconds: 15),
    Duration retryBackoff = const Duration(seconds: 1),
  }) : _httpClient = httpClient ?? http.Client(),
       _timeout = timeout,
       _retryBackoff = retryBackoff;

  final http.Client _httpClient;
  final Duration _timeout;
  // Three minutes for the body, one minute for storage and response margin.
  static const _uploadTimeout = Duration(minutes: 4, seconds: 20);

  /// First pause between retries of the two session requests that must not be
  /// lost: the bootstrap exchange and the token refresh. Tests pass
  /// [Duration.zero]; three attempts with this default stay inside both the
  /// bootstrap token's two-minute lifetime and the server's reuse grace.
  final Duration _retryBackoff;
  final StreamController<void> _subscriptionExpiredController =
      StreamController<void>.broadcast();

  http.Client get httpClient => _httpClient;
  Stream<void> get subscriptionExpired => _subscriptionExpiredController.stream;

  String? accessToken;
  String? refreshToken;
  Future<void> Function(String accessToken, String refreshToken)?
  _onTokensUpdated;
  Future<void> Function()? _onSessionExpired;
  Future<bool>? _refreshInFlight;

  void setAccessToken(String? token) => accessToken = token;

  void setTokens({String? accessToken, String? refreshToken}) {
    this.accessToken = accessToken;
    this.refreshToken = refreshToken;
  }

  Future<bool> refreshAccessToken() async {
    final refreshed = await _refreshTokens();
    if (!refreshed) await _expireSession();
    return refreshed;
  }

  Future<void> expireSession() => _expireSession();

  void setSessionHandlers({
    Future<void> Function(String accessToken, String refreshToken)?
    onTokensUpdated,
    Future<void> Function()? onSessionExpired,
  }) {
    _onTokensUpdated = onTokensUpdated;
    _onSessionExpired = onSessionExpired;
  }

  Future<Map<String, dynamic>> requestSMSCode(String phone) =>
      _postJson('/api/v1/auth/sms/request', {'phone': phone}, retry: false);

  Future<void> registerPushInstallationId(
    String installationId,
    String platform,
  ) async {
    await _postJson('/api/v1/push-tokens', {
      'installation_id': installationId,
      'target_type': 'fid',
      'platform': platform,
    });
  }

  Future<void> unregisterPushInstallationId(String installationId) async {
    final response = await _send(
      () => _httpClient.delete(
        ApiConfig.endpoint('/api/v1/push-tokens'),
        headers: _headers(),
        body: jsonEncode({
          'installation_id': installationId,
          'target_type': 'fid',
        }),
      ),
    );
    _decodeAny(response);
  }

  Future<Map<String, dynamic>> verifySMSCode(String phone, String code) async {
    final data = await _postJson('/api/v1/auth/sms/verify', {
      'phone': phone,
      'code': code,
    }, retry: false);
    final token = data['access_token']?.toString() ?? '';
    if (token.isNotEmpty) accessToken = token;
    return data;
  }

  /// Exchanges the single-use bootstrap token from SMS verification for a real
  /// session.
  ///
  /// The SMS code is already consumed by the time this runs, and the bootstrap
  /// token lives only two minutes, so losing this one request used to cost the
  /// user a whole new code — one of six they get per hour. A transient failure
  /// is therefore retried while the token is still alive; a definitive answer
  /// from the server is surfaced at once.
  Future<ApiSessionTokens> createRefreshSession({
    String deviceName = 'mobile',
  }) async {
    final data = await _withRetries(
      () => _postJson('/api/v1/auth/session', {
        'device_name': deviceName,
      }, retry: false),
    );
    final access = data['access_token']?.toString() ?? '';
    final token = data['refresh_token']?.toString() ?? '';
    if (access.isEmpty || token.isEmpty) {
      throw const ApiException(500, 'Сервер не вернул токены сессии');
    }
    accessToken = access;
    refreshToken = token;
    return ApiSessionTokens(accessToken: access, refreshToken: token);
  }

  Future<void> logoutSession() async {
    final token = refreshToken;
    if (token != null && token.isNotEmpty) {
      try {
        await _postJson('/api/v1/auth/session/logout', {
          'refresh_token': token,
        });
      } catch (_) {
        // Local logout must still complete when the server is unavailable.
      }
    }
    await _expireSession();
  }

  Future<void> deleteAccount() async {
    await deleteJson('/api/v1/account');
  }

  Future<List<dynamic>> listProjects({bool includeArchived = false}) async =>
      _asList(
        await getJson(
          '/api/v1/projects',
          includeArchived ? {'include_archived': 'true'} : null,
        ),
      );

  Future<Map<String, dynamic>> getProject(String projectId) async {
    final data = await getJson('/api/v1/projects/${_segment(projectId)}');
    if (data is Map<String, dynamic>) return data;
    throw const ApiException(500, 'Сервер вернул некорректные данные объекта');
  }

  Future<Map<String, dynamic>> createProject(
    String name,
    String address, {
    required String startDate,
    double budgetAmount = 0,
    String currency = 'KGS',
    String? requestKey,
  }) => _postJson('/api/v1/projects', {
    'name': name,
    'address': address,
    'start_date': startDate,
    'budget_amount': budgetAmount,
    'currency': currency,
  }, requestKey: requestKey);

  Future<Map<String, dynamic>> createProjectWithCover({
    required String name,
    required String address,
    required String startDate,
    required String filePath,
    required String fileName,
    double budgetAmount = 0,
    String currency = 'KGS',
    void Function(int)? onProgress,
    String? requestKey,
  }) async {
    Future<http.Response> sendUpload() async {
      final request = UploadRequest(
        ApiConfig.endpoint('/api/v1/projects/create-with-cover'),
        onProgress,
      );
      if (requestKey != null) request.headers['Idempotency-Key'] = requestKey;
      request.headers['Accept'] = 'application/json';
      final token = accessToken;
      if (token != null && token.isNotEmpty) {
        request.headers['Authorization'] = 'Bearer $token';
      }
      request.fields['name'] = name;
      request.fields['address'] = address;
      request.fields['start_date'] = startDate;
      request.fields['budget_amount'] = budgetAmount.toString();
      request.fields['currency'] = currency;
      if (_httpClient is DemoHttpClient) {
        request.fields['demo_cover_path'] = filePath;
      }
      request.files.add(
        await http.MultipartFile.fromPath(
          'cover',
          filePath,
          filename: fileName,
        ),
      );
      final streamed = await _httpClient.send(request);
      return http.Response.fromStream(streamed);
    }

    final response = await _send(sendUpload, timeout: _uploadTimeout);
    return _decodeObject(response);
  }

  Future<Map<String, dynamic>> updateProject(
    String projectId,
    String name,
    String address, {
    String status = 'active',
    String? startDate,
    double? budgetAmount,
    String? currency,
  }) => patchJson('/api/v1/projects/${_segment(projectId)}', {
    'name': name,
    'address': address,
    'status': status,
    'start_date': ?startDate,
    'budget_amount': ?budgetAmount,
    'currency': ?currency,
  });

  Future<void> deleteProject(String projectId) async {
    await deleteJson('/api/v1/projects/${_segment(projectId)}');
  }

  Future<List<dynamic>> listCostItems(String projectId) async =>
      _asList(await getJson('/api/v1/cost-items', {'project_id': projectId}));

  /// The full response, which also carries the server-side totals and whether
  /// more expenses exist beyond this page.
  Future<Map<String, dynamic>> getCostItemsPage(String projectId) async {
    final data = await getJson('/api/v1/cost-items', {'project_id': projectId});
    if (data is Map<String, dynamic>) return data;
    return {'items': data is List ? data : const <dynamic>[]};
  }

  Future<Map<String, dynamic>> searchExpensesWithAI({
    bool allowExternalAI = false,
    required String projectId,
    required String query,
    String? searchQuery,
    String? fromDate,
    String? toDate,
  }) async {
    final response = await _send(
      () => _httpClient.post(
        ApiConfig.endpoint('/api/v1/expense-ai/search'),
        headers: _headers(),
        body: jsonEncode({
          'project_id': projectId,
          'query': query,
          'allow_external_ai': allowExternalAI,
          'search_query': ?searchQuery,
          if (fromDate != null && toDate != null) ...{
            'from_date': fromDate,
            'to_date': toDate,
          },
        }),
      ),
      timeout: const Duration(seconds: 90),
    );
    return _decodeObject(response);
  }

  Future<Map<String, dynamic>> createCostItem({
    required String projectId,
    required String title,
    required double amount,
    required String spentAt,
    String description = '',
    String category = 'other',
    String currency = 'KGS',
    String vendor = '',
    String? receiptFileId,
    String? requestKey,
  }) => _postJson('/api/v1/cost-items', {
    'project_id': projectId,
    'title': title,
    'amount': amount,
    'description': description,
    'category': category,
    'currency': currency,
    'vendor': vendor,
    'spent_at': spentAt,
    'receipt_file_id': ?receiptFileId,
  }, requestKey: requestKey);

  /// Sends only the fields the caller wants to change. Posting defaults for
  /// the rest used to move a USD expense to KGS and erase its vendor whenever
  /// someone fixed a typo in the title.
  Future<Map<String, dynamic>> updateCostItem({
    required String costItemId,
    required String title,
    required double amount,
    required String spentAt,
    String description = '',
    String? category,
    String? currency,
    String? vendor,
    String? receiptFileId,
  }) => patchJson('/api/v1/cost-items/${_segment(costItemId)}', {
    'title': title,
    'amount': amount,
    'description': description,
    'category': ?category,
    'currency': ?currency,
    'vendor': ?vendor,
    'spent_at': spentAt,
    'receipt_file_id': ?receiptFileId,
  });

  Future<void> deleteCostItem(String costItemId) async {
    await deleteJson('/api/v1/cost-items/${_segment(costItemId)}');
  }

  Future<List<dynamic>> listDailyReports(String projectId) async => _asList(
    await getJson('/api/v1/daily-reports', {'project_id': projectId}),
  );

  Future<Map<String, dynamic>> createDailyReport({
    required String projectId,
    required String summary,
    required int workersCount,
    String issues = '',
    String? reportDate,
  }) => postJson('/api/v1/daily-reports', {
    'project_id': projectId,
    'summary': summary,
    'workers_count': workersCount,
    'issues': issues,
    'report_date': ?reportDate,
  });

  Future<Map<String, dynamic>> updateDailyReport({
    required String reportId,
    required String summary,
    required int workersCount,
    String issues = '',
    String? reportDate,
  }) => patchJson('/api/v1/daily-reports/${_segment(reportId)}', {
    'summary': summary,
    'workers_count': workersCount,
    'issues': issues,
    'report_date': ?reportDate,
  });

  Future<void> deleteDailyReport(String reportId) async {
    await deleteJson('/api/v1/daily-reports/${_segment(reportId)}');
  }

  Future<List<dynamic>> listTasks(String projectId) async =>
      _asList(await getJson('/api/v1/tasks', {'project_id': projectId}));

  Future<Map<String, dynamic>> createTask({
    required String projectId,
    required String title,
    String description = '',
    String status = 'open',
    String? dueDate,
  }) => postJson('/api/v1/tasks', {
    'project_id': projectId,
    'title': title,
    'description': description,
    'status': status,
    'due_date': ?dueDate,
  });

  Future<Map<String, dynamic>> updateTask({
    required String taskId,
    required String title,
    String description = '',
    String status = 'open',
    String? dueDate,
  }) => patchJson('/api/v1/tasks/${_segment(taskId)}', {
    'title': title,
    'description': description,
    'status': status,
    'due_date': ?dueDate,
  });

  Future<void> deleteTask(String taskId) async {
    await deleteJson('/api/v1/tasks/${_segment(taskId)}');
  }

  Future<List<dynamic>> listFiles(String projectId) async =>
      _asList(await getJson('/api/v1/files', {'project_id': projectId}));

  Future<Map<String, dynamic>> createFileMetadata({
    required String projectId,
    required String kind,
    required String originalName,
    required String storagePath,
    required String contentType,
    required int sizeBytes,
  }) => postJson('/api/v1/files', {
    'project_id': projectId,
    'kind': kind,
    'original_name': originalName,
    'storage_path': storagePath,
    'content_type': contentType,
    'size_bytes': sizeBytes,
  });

  Future<Map<String, dynamic>> uploadProjectFile({
    required String projectId,
    required String kind,
    required String filePath,
    required String fileName,
    String? uploadKey,
    void Function(int)? onProgress,
  }) async {
    final key = uploadKey ?? newWriteKey();
    Future<http.Response> sendUpload() async {
      final request = UploadRequest(
        ApiConfig.endpoint('/api/v1/files/upload'),
        onProgress,
      );
      request.headers['Idempotency-Key'] = key;
      request.headers['Accept'] = 'application/json';
      final token = accessToken;
      if (token != null && token.isNotEmpty) {
        request.headers['Authorization'] = 'Bearer $token';
      }
      request.fields['project_id'] = projectId;
      request.fields['kind'] = kind;
      if (_httpClient is DemoHttpClient) {
        request.fields['demo_cover_path'] = filePath;
      }
      request.files.add(
        await http.MultipartFile.fromPath('file', filePath, filename: fileName),
      );
      final streamed = await _httpClient.send(request);
      return http.Response.fromStream(streamed);
    }

    final response = await _send(sendUpload, timeout: _uploadTimeout);
    return _decodeObject(response);
  }

  Future<void> deleteFile(String fileId) async {
    await deleteJson('/api/v1/files/${_segment(fileId)}');
  }

  Future<List<dynamic>> listAuditLogs(String projectId) async =>
      _asList(await getJson('/api/v1/audit-logs', {'project_id': projectId}));

  Future<Map<String, dynamic>> getSupportChannels() async {
    final data = await getJson('/api/v1/support/channels');
    if (data is Map<String, dynamic>) return data;
    throw const ApiException(
      500,
      'Сервер вернул некорректные каналы поддержки',
    );
  }

  Future<Map<String, dynamic>> createSupportTicket({
    required String subject,
    required String message,
  }) => postJson('/api/v1/support/tickets', {
    // The backend keeps the provider contract; users do not choose a channel.
    'channel': 'telegram',
    'subject': subject,
    'message': message,
  });

  Future<Map<String, dynamic>> postJson(
    String path,
    Map<String, dynamic> body,
  ) => _postJson(path, body);

  Future<Map<String, dynamic>> _postJson(
    String path,
    Map<String, dynamic> body, {
    bool retry = true,
    bool includeBearer = true,
    String? requestKey,
  }) async {
    final response = await _send(
      () => _httpClient.post(
        ApiConfig.endpoint(path),
        headers: {
          ..._headers(includeBearer: includeBearer),
          'Idempotency-Key': ?requestKey,
        },
        body: jsonEncode(body),
      ),
      retry: retry,
    );
    return _decodeObject(response);
  }

  Future<Map<String, dynamic>> patchJson(
    String path,
    Map<String, dynamic> body, [
    Map<String, String>? query,
  ]) async {
    final response = await _send(
      () => _httpClient.patch(
        ApiConfig.endpoint(path, query),
        headers: _headers(),
        body: jsonEncode(body),
      ),
    );
    return _decodeObject(response);
  }

  Future<dynamic> getJson(String path, [Map<String, String>? query]) async {
    final response = await _send(
      () =>
          _httpClient.get(ApiConfig.endpoint(path, query), headers: _headers()),
    );
    return _decodeAny(response);
  }

  Future<dynamic> deleteJson(String path, [Map<String, String>? query]) async {
    final response = await _send(
      () => _httpClient.delete(
        ApiConfig.endpoint(path, query),
        headers: _headers(),
      ),
    );
    return _decodeAny(response);
  }

  Future<http.Response> _send(
    Future<http.Response> Function() request, {
    bool retry = true,
    Duration? timeout,
  }) async {
    final sentAccessToken = accessToken;
    final response = await _perform(request, timeout: timeout);
    if (response.statusCode != 401 || !retry) return response;

    // Another request already rotated the tokens while this one was in
    // flight: retry with the new access token instead of refreshing again.
    final current = accessToken;
    if (current != null && current.isNotEmpty && current != sentAccessToken) {
      final retried = await _perform(request, timeout: timeout);
      if (retried.statusCode == 401) await _expireSession();
      return retried;
    }

    // Throws ApiException on transient failures, which keeps the session.
    final refreshed = await _refreshTokens();
    if (!refreshed) {
      await _expireSession();
      return response;
    }

    final retried = await _perform(request, timeout: timeout);
    if (retried.statusCode == 401) await _expireSession();
    return retried;
  }

  /// Retries [request] while the failure is transient.
  ///
  /// Used for the two session requests whose loss costs the user their login:
  /// the bootstrap exchange and the token refresh. Three attempts, so the worst
  /// case (two 15-second timeouts plus the pauses) stays under the bootstrap
  /// token's two-minute lifetime and the server's reuse grace. A definitive
  /// answer from the server — including the 401 that means the token was
  /// already consumed — is returned at once, because repeating cannot help.
  Future<T> _withRetries<T>(Future<T> Function() request) async {
    const attempts = 3;
    for (var attempt = 1; ; attempt++) {
      try {
        return await request();
      } on ApiException catch (error) {
        final transient =
            error.statusCode == 0 ||
            error.statusCode == 408 ||
            error.statusCode == 429 ||
            error.statusCode >= 500;
        if (!transient || attempt >= attempts) rethrow;
        await Future<void>.delayed(_retryBackoff * attempt);
      }
    }
  }

  Future<http.Response> _perform(
    Future<http.Response> Function() request, {
    Duration? timeout,
  }) async {
    try {
      return await request().timeout(timeout ?? _timeout);
    } on TimeoutException {
      throw const ApiException(
        408,
        'Время ожидания истекло. Проверьте интернет и доступность сервера.',
      );
    } on http.ClientException catch (error) {
      throw ApiException(0, error.message);
    }
  }

  Future<bool> _refreshTokens() {
    final existing = _refreshInFlight;
    if (existing != null) return existing;
    final future = _doRefreshTokens();
    _refreshInFlight = future;
    return future.whenComplete(() => _refreshInFlight = null);
  }

  /// Returns false only when the server definitively rejected the refresh
  /// token (400/401/403). Network errors, timeouts, rate limits and server
  /// errors throw [ApiException] so callers keep the stored session.
  ///
  /// A lost response is the dangerous case: the server rotated the token but
  /// this client never saw the new one, so it keeps presenting the old one. The
  /// server accepts that as a retry only for a short while, and after that it
  /// revokes the session as suspected theft — a full login by SMS. Retrying
  /// right away, inside that window, turns the lost response back into a
  /// success.
  Future<bool> _doRefreshTokens() => _withRetries(_refreshTokensOnce);

  Future<bool> _refreshTokensOnce() async {
    final token = refreshToken;
    if (token == null || token.isEmpty) return false;

    final response = await _perform(
      () => _httpClient.post(
        ApiConfig.endpoint('/api/v1/auth/session/refresh'),
        headers: _headers(includeBearer: false),
        body: jsonEncode({'refresh_token': token}),
      ),
    );
    if (_isRefreshRejected(response.statusCode)) return false;
    if (response.statusCode >= 400) {
      throw ApiException(
        response.statusCode,
        'Не удалось обновить сессию. Попробуйте ещё раз.',
      );
    }
    final Map<String, dynamic> data;
    try {
      data = _decodeObject(response);
    } catch (_) {
      throw const ApiException(
        502,
        'Сервер вернул некорректный ответ. Попробуйте ещё раз.',
      );
    }
    final newAccess = data['access_token']?.toString() ?? '';
    final newRefresh = data['refresh_token']?.toString() ?? '';
    if (newAccess.isEmpty || newRefresh.isEmpty) {
      throw const ApiException(
        502,
        'Сервер вернул некорректный ответ. Попробуйте ещё раз.',
      );
    }

    accessToken = newAccess;
    refreshToken = newRefresh;
    final handler = _onTokensUpdated;
    if (handler != null) await handler(newAccess, newRefresh);
    return true;
  }

  static bool _isRefreshRejected(int statusCode) =>
      statusCode == 400 || statusCode == 401 || statusCode == 403;

  Future<void> _expireSession() async {
    accessToken = null;
    refreshToken = null;
    final handler = _onSessionExpired;
    if (handler != null) await handler();
  }

  /// Percent-encodes a single path segment such as a resource id.
  static String _segment(String value) => Uri.encodeComponent(value);

  Map<String, String> _headers({bool includeBearer = true}) => {
    'Content-Type': 'application/json',
    'Accept': 'application/json',
    if (includeBearer && accessToken != null && accessToken!.isNotEmpty)
      'Authorization': 'Bearer $accessToken',
  };

  Map<String, dynamic> _decodeObject(http.Response response) {
    final data = _decodeAny(response);
    if (data is Map<String, dynamic>) return data;
    return {'data': data};
  }

  dynamic _decodeAny(http.Response response) {
    final body = response.body.trim().isEmpty ? '{}' : response.body;
    late final dynamic data;
    try {
      data = jsonDecode(body);
    } on FormatException {
      throw ApiException(
        response.statusCode,
        'Сервер вернул некорректный ответ',
      );
    }
    if (response.statusCode >= 400) {
      final message = data is Map<String, dynamic>
          ? data['error']?.toString()
          : null;
      final code = data is Map<String, dynamic>
          ? data['code']?.toString()
          : null;
      final error = ApiException(
        response.statusCode,
        message ?? 'Не удалось выполнить запрос',
        code: code,
      );
      if (error.isSubscriptionExpired) {
        _subscriptionExpiredController.add(null);
      }
      throw error;
    }
    return data;
  }

  List<dynamic> _asList(dynamic data) {
    if (data is List<dynamic>) return data;
    if (data is Map<String, dynamic>) {
      for (final key in const [
        'items',
        'data',
        'results',
        'projects',
        'cost_items',
        'daily_reports',
        'tasks',
        'files',
        'audit_logs',
      ]) {
        final value = data[key];
        if (value is List<dynamic>) return value;
      }
    }
    return const <dynamic>[];
  }

  void close() {
    _subscriptionExpiredController.close();
    _httpClient.close();
  }
}

class ApiException implements Exception {
  const ApiException(this.statusCode, this.message, {this.code});

  /// Machine-readable error code sent by the backend as `{"code": ...}`.
  static const subscriptionExpiredCode = 'subscription_expired';

  final int statusCode;
  final String message;
  final String? code;

  bool get isNetworkError => statusCode == 0 || statusCode == 408;
  bool get isUnauthorized => statusCode == 401;
  bool get isSubscriptionExpired {
    if (statusCode != 403) return false;
    final errorCode = code;
    if (errorCode != null && errorCode.isNotEmpty) {
      return errorCode == subscriptionExpiredCode;
    }
    // Fallback for backends that only send the English message text.
    return message.toLowerCase().contains('subscription is expired');
  }

  @override
  String toString() => 'ApiException($statusCode): $message';
}

class ApiSessionTokens {
  const ApiSessionTokens({
    required this.accessToken,
    required this.refreshToken,
  });

  final String accessToken;
  final String refreshToken;
}
