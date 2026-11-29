import 'package:online_prorab/services/api_client.dart';
import 'package:online_prorab/services/auth_repository.dart';

/// Turns an API or auth failure into the sentence the user reads.
///
/// The backend writes its own Russian messages and they carry the detail that
/// matters (which limit was hit, that storage is full rather than the file too
/// large), so those are kept verbatim; English technical detail never reaches
/// the screen.
String localizedApiError(Object? error) {
  if (error is ApiException) {
    return _localizedApiErrorMessage(
      statusCode: error.statusCode,
      message: error.message,
    );
  }
  if (error is AuthException) {
    return _localizedApiErrorMessage(message: error.message);
  }
  return _localizedApiErrorMessage(message: error?.toString() ?? '');
}

String _localizedApiErrorMessage({int? statusCode, required String message}) {
  const generic =
      'Не удалось выполнить запрос. Проверьте соединение и повторите.';
  final normalized = message
      .replaceFirst(
        RegExp(r'^(ApiException|AuthException|FormatException|Exception):?\s*'),
        '',
      )
      .trim();
  final lower = normalized.toLowerCase();

  if (statusCode == 0 ||
      statusCode == 408 ||
      lower.contains('timeout') ||
      lower.contains('timed out') ||
      lower.contains('connection') ||
      lower.contains('network') ||
      lower.contains('clientexception')) {
    return 'Не удалось подключиться к серверу. Проверьте интернет и повторите.';
  }
  if (lower.contains('subscription') && lower.contains('expired')) {
    return 'Срок действия подписки закончился. Доступ к этому действию приостановлен.';
  }
  // The backend writes its own Russian messages and they say far more than a
  // generic line per status code: which limit was reached, that the project
  // storage is full rather than the file too big, what to do next. Keep them
  // and fall back to the generic wording only for English technical detail.
  if (RegExp(r'[А-Яа-яЁё]').hasMatch(normalized)) return normalized;
  // A wrong or stale login code is not an expired session: saying so sends the
  // user looking for a problem with their account instead of retyping a code.
  if (lower.contains('invalid or expired code')) {
    return 'Неверный или устаревший код. Запросите новый код.';
  }
  if (lower.contains('verification attempts') || lower.contains('too many attempts')) {
    return 'Слишком много попыток. Запросите новый код.';
  }
  if (statusCode == 401 ||
      lower.contains('session expired') ||
      lower.contains('unauthorized') ||
      lower.contains('access token')) {
    return 'Сессия истекла. Войдите снова.';
  }
  if (statusCode == 403 ||
      lower.contains('subscription') ||
      lower.contains('forbidden')) {
    return 'Доступ к этому действию ограничен. Проверьте статус доступа или права.';
  }
  if (statusCode == 404 || lower.contains('not found')) {
    return 'Запрашиваемые данные не найдены.';
  }
  if (statusCode == 413 ||
      lower.contains('too large') ||
      lower.contains('payload')) {
    return 'Файл слишком большой. Выберите файл меньшего размера.';
  }
  if (statusCode == 429 || lower.contains('too many')) {
    return 'Слишком много запросов. Повторите попытку позже.';
  }
  if (lower.contains('sms') && lower.contains('unavailable')) {
    return 'Сервис SMS временно недоступен. Повторите попытку позже.';
  }
  if (lower.contains('sms') || lower.contains('code')) {
    return 'Не удалось отправить или проверить код. Повторите попытку позже.';
  }
  if (statusCode != null && statusCode >= 500) {
    return 'На сервере произошла ошибка. Повторите попытку позже.';
  }
  if (lower.contains('invalid json') ||
      lower.contains('invalid project') ||
      lower.contains('support channels') ||
      lower.contains('refresh token') ||
      lower.contains('request failed') ||
      lower.contains('backend returned') ||
      lower.contains('backend did not return') ||
      lower.contains('failed')) {
    return generic;
  }
  return generic;
}
