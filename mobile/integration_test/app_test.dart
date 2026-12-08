// The whole app against a real server: sign in with an SMS code, create a
// project, archive it, bring it back, and walk every section a prorab uses.
//
// Maestro drives the same app, but it only sees what is drawn. This test
// asserts widgets — a tooltip, the number of text fields on a screen, a
// dialog — and it covers what Maestro does not touch at all: editing a
// project, archiving and restoring it, and the invite dialog.
//
// It needs the local stack from backend/e2e/docker-compose.e2e.yml. That
// stack hands the login code back in the response, which is how a throwaway
// account signs in with no SMS gateway behind it.
//
// Every tap goes through `tapVisible`, never `tester.tap`: this app answers
// most actions with a snack bar, and a snack bar quietly eats the next tap
// aimed at what it covers.
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:online_prorab/main.dart' as app;

import 'wait.dart';

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets('server connected app flow', (tester) async {
    app.main();
    await waitForLoginScreen(tester);

    // A number nobody has used before: the trial is granted once per phone,
    // and a reused number would start the run with an expired account.
    final suffix = DateTime.now().millisecondsSinceEpoch.toString().substring(
      7,
    );
    final phone = '+996700$suffix';
    await tester.enterText(find.byType(TextField).first, phone);
    await tapVisible(tester, find.text('Получить код'));
    await waitFor(tester, find.textContaining('Код для разработки:'));
    final devText = tester
        .widget<Text>(find.textContaining('Код для разработки:'))
        .data!;
    final code = RegExp(r'\d{6}').firstMatch(devText)!.group(0)!;
    await tester.enterText(find.byType(TextField).at(1), code);
    await tapVisible(tester, find.text('Войти'));
    await waitFor(tester, find.byTooltip('Добавить объект'));

    await tapVisible(tester, find.byTooltip('Добавить объект'));
    await waitFor(tester, find.text('Новый объект'));
    final projectName = 'UI test ${DateTime.now().millisecondsSinceEpoch}';
    final nameField = find.byWidgetPredicate(
      (widget) =>
          widget is TextField &&
          widget.decoration?.hintText == 'Например: Дом в Кок-Жаре',
    );
    final addressField = find.byWidgetPredicate(
      (widget) =>
          widget is TextField &&
          widget.decoration?.hintText ==
              'Например: с. Кок-Жар, ул. Центральная, 10',
    );
    expect(nameField, findsOneWidget);
    expect(addressField, findsOneWidget);
    await tester.enterText(nameField, projectName);
    await tester.enterText(addressField, 'Тестовый адрес, 1');

    final datePicker = find.ancestor(
      of: find.byType(InputDecorator),
      matching: find.byType(InkWell),
    );
    expect(datePicker, findsOneWidget);
    await tapVisible(tester, datePicker);
    await tester.pump(const Duration(milliseconds: 500));
    final dateDialog = find.byType(Dialog);
    if (dateDialog.evaluate().isNotEmpty) {
      final dialogButtons = find.byType(TextButton);
      if (dialogButtons.evaluate().isNotEmpty) {
        await tapVisible(tester, dialogButtons.last);
      }
    }
    await tester.pumpAndSettle();

    await tapVisible(tester, find.text('Создать объект'));
    await waitUntilGone(tester, find.text('Новый объект'));
    await waitFor(tester, find.text(projectName));

    // Archiving is how a finished object leaves the list without its data
    // being deleted, so both directions are checked.
    final editButton = find.byTooltip('Изменить объект');
    expect(editButton, findsOneWidget);
    await tapVisible(tester, editButton);
    await waitFor(tester, find.text('Изменить объект'));
    await waitFor(tester, find.text('Архивировать объект'));
    await tester.scrollUntilVisible(
      find.text('Архивировать объект'),
      500,
      scrollable: find.byType(Scrollable).first,
    );
    await tapVisible(tester, find.text('Архивировать объект'));
    await waitFor(tester, find.text('Архивировать'));
    await tapVisible(tester, find.text('Архивировать'));
    await waitUntilGone(tester, find.text('Изменить объект'));
    await waitFor(tester, find.byTooltip('Добавить объект'));

    await tapVisible(tester, find.text('Архивные объекты'));
    await waitFor(tester, find.text(projectName));
    final archivedEditButton = find.byTooltip('Изменить объект');
    expect(archivedEditButton, findsOneWidget);
    await tapVisible(tester, archivedEditButton);
    await waitFor(tester, find.text('Изменить объект'));
    await waitFor(tester, find.text('Восстановить объект'));
    await tester.scrollUntilVisible(
      find.text('Восстановить объект'),
      500,
      scrollable: find.byType(Scrollable).first,
    );
    await tapVisible(tester, find.text('Восстановить объект'));
    await waitUntilGone(tester, find.text('Изменить объект'));
    await waitFor(tester, find.text('Архивные объекты'));
    await tapVisible(tester, find.text('Архивные объекты'));
    await waitFor(tester, find.text(projectName));

    await tapVisible(tester, find.text(projectName));
    await waitFor(tester, inAppBar('Обзор объекта'));
    await tapVisible(tester, find.byTooltip('Дополнительно'));
    await waitFor(tester, find.text('Обновить'));
    await tapVisible(tester, find.text('Обновить'));
    await tester.pumpAndSettle();
    await tapVisible(tester, find.text('Расходы').last);
    await tester.pumpAndSettle();
    expect(inAppBar('Расходы объекта'), findsOneWidget);
    await tapVisible(tester, find.text('Отчёты').last);
    await tester.pumpAndSettle();
    expect(inAppBar('Отчёт расходов'), findsOneWidget);
    await tapVisible(tester, find.text('Ещё'));
    await waitFor(tester, inAppBar('Разделы объекта'));

    // Support is the one way out when someone is stuck, so the round trip is
    // checked: two fields, a send, and the server's own answer. The local
    // stack has no Telegram credentials, so it confirms the ticket was stored.
    await tapVisible(tester, find.text('Техподдержка'));
    await waitFor(tester, find.text('Отправить обращение'));
    final supportFields = find.byType(TextField);
    expect(supportFields, findsNWidgets(2));
    await tester.enterText(supportFields.first, 'Проверка поддержки');
    await tester.enterText(
      supportFields.last,
      'Тест сохранения обращения без API-ключей',
    );
    await tapVisible(tester, find.text('Отправить обращение'));
    await waitFor(tester, find.textContaining('Обращение сохранено'));
    await popUntilGone(tester, find.text('Отправить обращение'));
    await waitFor(tester, inAppBar('Разделы объекта'));

    // A fresh account is on the trial, and the screen has to say so from the
    // server's answer rather than guess. The store rules forbid pointing
    // anyone at a checkout outside the app, so support is the only action.
    await tapVisible(tester, find.text('Подписка и доступ'));
    await waitFor(tester, inAppBar('Подписка'));
    await waitFor(tester, find.text('30 дней бесплатно'));
    expect(find.textContaining('Пробный период'), findsOneWidget);
    await tester.scrollUntilVisible(
      find.text('Написать в поддержку'),
      200,
      scrollable: find.ancestor(
        of: find.text('30 дней бесплатно'),
        matching: find.byType(Scrollable),
      ),
    );
    expect(find.text('Написать в поддержку'), findsOneWidget);
    expect(find.text('Тариф не загружен'), findsNothing);
    await tapVisible(tester, find.byTooltip('Закрыть'));
    await waitUntilGone(tester, find.text('Написать в поддержку'));
    await waitFor(tester, inAppBar('Разделы объекта'));

    // Everything below is one list, and it has been scrolled about by the taps
    // above, so each card is scrolled to before it is used: a card far enough
    // off screen is not merely invisible, it is not built, and no finder can
    // reach it.
    final sections = find.ancestor(
      of: find.text('Подписка и доступ'),
      matching: find.byType(Scrollable),
    );

    // The report hands the PDF to whatever app opens one, which is nothing a
    // CI emulator can answer for; that the section is offered is the part
    // this test can honestly assert. Maestro checks the report screen itself.
    await tester.scrollUntilVisible(
      find.text('Отчёт расходов').hitTestable(),
      200,
      scrollable: sections,
    );
    expect(find.text('Отчёт расходов').hitTestable(), findsOneWidget);

    // `hitTestable` picks the Команда that is on screen. The overview tab
    // offers it too and is still built behind this one, but an IndexedStack
    // hit-tests only the tab it shows.
    await tester.scrollUntilVisible(
      find.text('Команда').hitTestable(),
      -200,
      scrollable: sections,
    );
    await tapVisible(tester, find.text('Команда').hitTestable());
    await waitFor(tester, inAppBar('Команда'));
    // By type alone this would also match the add-object button on the project
    // list, which is still in the tree two routes below.
    await tapVisible(
      tester,
      find.widgetWithText(FloatingActionButton, 'Добавить участника'),
    );
    await waitFor(tester, find.byType(AlertDialog));
    await tapVisible(tester, find.text('Отмена'));
    await waitUntilGone(tester, find.byType(AlertDialog));
    await popUntilGone(tester, inAppBar('Команда'));
    await waitFor(tester, inAppBar('Разделы объекта'));

    await tapVisible(tester, find.text('Обзор'));
    await waitFor(tester, inAppBar('Обзор объекта'));
    await popUntilGone(tester, inAppBar('Обзор объекта'));
    await waitFor(tester, find.byTooltip('Добавить объект'));

    await tapVisible(tester, find.text('Профиль').last);
    await waitFor(tester, find.text('Выйти'));
    await tapVisible(tester, find.text('Выйти'));
    // Signing out has to end at the login screen; a session left behind would
    // let the next person on the phone straight into someone else's objects.
    await waitFor(tester, find.text('Получить код'));
    expect(tester.takeException(), isNull);

    // Unmount the app so long-lived realtime streams are closed before tearDownAll.
    runApp(const SizedBox.shrink());
    await tester.pumpAndSettle();
  });
}
