import 'package:flutter_test/flutter_test.dart';
import 'package:online_prorab/services/api_client.dart';
import 'package:online_prorab/services/api_error_messages.dart';

void main() {
  test('keeps the server its own Russian explanation', () {
    // The backend says which limit was reached and what to do about it; a
    // generic "access restricted" line used to replace all of it.
    const planLimit =
        'Достигнут лимит активных объектов тарифа. Архивируйте другой объект или смените тариф.';
    expect(localizedApiError(const ApiException(403, planLimit)), planLimit);

    const storageFull =
        'Хранилище проекта заполнено (5 ГБ). Удалите ненужные файлы.';
    expect(
      localizedApiError(const ApiException(413, storageFull)),
      storageFull,
    );

    const memberLimit =
        'Достигнут лимит участников тарифа. Смените тариф, чтобы добавить больше людей. На пробном периоде участников добавить нельзя.';
    expect(
      localizedApiError(const ApiException(403, memberLimit)),
      memberLimit,
    );
  });

  test('a wrong login code is not reported as an expired session', () {
    final message = localizedApiError(
      const ApiException(401, 'invalid or expired code'),
    );
    expect(message, contains('код'));
    expect(message, isNot(contains('Сессия истекла')));
  });

  test('English technical detail never reaches the user', () {
    expect(
      localizedApiError(
        const ApiException(403, 'project management permission required'),
      ),
      'Доступ к этому действию ограничен. Проверьте статус доступа или права.',
    );
    expect(
      localizedApiError(const ApiException(500, 'failed to read cost items')),
      'На сервере произошла ошибка. Повторите попытку позже.',
    );
  });

  test('a lost connection still reads as a connection problem', () {
    expect(
      localizedApiError(const ApiException(0, 'Connection refused')),
      contains('интернет'),
    );
  });

  test('an expired subscription keeps its own wording', () {
    expect(
      localizedApiError(const ApiException(403, 'subscription expired')),
      contains('подписки'),
    );
  });
}
