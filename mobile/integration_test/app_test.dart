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
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:online_prorab/main.dart' as app;

Future<void> waitFor(WidgetTester tester, Finder finder) async {
  final deadline = DateTime.now().add(const Duration(seconds: 20));
  while (finder.evaluate().isEmpty && DateTime.now().isBefore(deadline)) {
    await tester.pump(const Duration(milliseconds: 250));
  }
  expect(finder, findsOneWidget);
}

/// Scrolls [finder] into view before tapping it. Flutter's own `tap` aims at
/// the widget's centre whether or not that point is on screen.
Future<void> tapVisible(WidgetTester tester, Finder finder) async {
  await tester.pumpAndSettle();
  if (finder.hitTestable().evaluate().isEmpty) {
    await tester.ensureVisible(finder);
    await tester.pumpAndSettle();
  }
  await tester.tap(finder.hitTestable());
  await tester.pumpAndSettle();
}

Future<void> waitUntilGone(WidgetTester tester, Finder finder) async {
  final deadline = DateTime.now().add(const Duration(seconds: 20));
  while (finder.evaluate().isNotEmpty && DateTime.now().isBefore(deadline)) {
    await tester.pump(const Duration(milliseconds: 250));
  }
  expect(finder, findsNothing);
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets('server connected app flow', (tester) async {
    await app.main();
    await tester.pump(const Duration(milliseconds: 500));
    await waitFor(tester, find.text('Получить код'));

    // A number nobody has used before: the trial is granted once per phone,
    // and a reused number would start the run with an expired account.
    final suffix = DateTime.now().millisecondsSinceEpoch.toString().substring(
      7,
    );
    final phone = '+996700$suffix';
    await tester.enterText(find.byType(TextField).first, phone);
    await tester.tap(find.text('Получить код'));
    await waitFor(tester, find.textContaining('Код для разработки:'));
    final devText = tester
        .widget<Text>(find.textContaining('Код для разработки:'))
        .data!;
    final code = RegExp(r'\d{6}').firstMatch(devText)!.group(0)!;
    await tester.enterText(find.byType(TextField).at(1), code);
    await tester.tap(find.text('Войти'));
    await waitFor(tester, find.byTooltip('Добавить объект'));

    await tester.tap(find.byTooltip('Добавить объект'));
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
    await tester.tap(datePicker);
    await tester.pump(const Duration(milliseconds: 500));
    final dateDialog = find.byType(Dialog);
    if (dateDialog.evaluate().isNotEmpty) {
      final dialogButtons = find.byType(TextButton);
      if (dialogButtons.evaluate().isNotEmpty) {
        await tester.tap(dialogButtons.last);
      }
    }
    await tester.pumpAndSettle();

    await tester.tap(find.text('Создать объект'));
    await waitUntilGone(tester, find.text('Новый объект'));
    await waitFor(tester, find.text(projectName));

    // Archiving is how a finished object leaves the list without its data
    // being deleted, so both directions are checked.
    final editButton = find.byTooltip('Изменить объект');
    expect(editButton, findsOneWidget);
    await tester.tap(editButton);
    await waitFor(tester, find.text('Изменить объект'));
    await waitFor(tester, find.text('Архивировать объект'));
    await tester.scrollUntilVisible(
      find.text('Архивировать объект'),
      500,
      scrollable: find.byType(Scrollable).first,
    );
    await tester.tap(find.text('Архивировать объект'));
    await waitFor(tester, find.text('Архивировать'));
    await tester.tap(find.text('Архивировать'));
    await waitUntilGone(tester, find.text('Изменить объект'));
    await waitFor(tester, find.byTooltip('Добавить объект'));

    await tester.tap(find.text('Архивные объекты'));
    await waitFor(tester, find.text(projectName));
    final archivedEditButton = find.byTooltip('Изменить объект');
    expect(archivedEditButton, findsOneWidget);
    await tester.tap(archivedEditButton);
    await waitFor(tester, find.text('Изменить объект'));
    await waitFor(tester, find.text('Восстановить объект'));
    await tester.scrollUntilVisible(
      find.text('Восстановить объект'),
      500,
      scrollable: find.byType(Scrollable).first,
    );
    await tester.tap(find.text('Восстановить объект'));
    await waitUntilGone(tester, find.text('Изменить объект'));
    await waitFor(tester, find.text('Архивные объекты'));
    await tester.tap(find.text('Архивные объекты'));
    await waitFor(tester, find.text(projectName));

    await tester.tap(find.text(projectName));
    await waitFor(tester, find.text('Обзор объекта'));
    await tester.tap(find.byTooltip('Дополнительно'));
    await waitFor(tester, find.text('Обновить'));
    await tester.tap(find.text('Обновить'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Расходы').last);
    await tester.pumpAndSettle();
    expect(find.text('Расходы объекта'), findsAtLeastNWidgets(1));
    await tester.tap(find.text('Отчёты').last);
    await tester.pumpAndSettle();
    expect(find.text('Отчёт расходов'), findsAtLeastNWidgets(1));
    await tester.tap(find.text('Ещё'));
    // The heading inside the list scrolls away. The app bar identifies the tab
    // even when returning from support or a subscription with the list scrolled.
    final sections = find.text('Разделы объекта');
    await waitFor(tester, sections);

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
    await tester.tap(find.text('Отправить обращение'));
    await waitFor(tester, find.textContaining('Обращение сохранено'));
    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();
    await waitFor(tester, sections);
    expect(find.textContaining('Обращение сохранено'), findsNothing);

    // A fresh account is on the trial, and the screen has to say so from the
    // server's answer rather than guess. The store rules forbid pointing
    // anyone at a checkout outside the app, so support is the only action.
    await tapVisible(tester, find.text('Подписка и доступ'));
    await waitFor(tester, find.text('Подписка'));
    await waitFor(tester, find.textContaining('Действует до '));
    expect(find.text('30 дней бесплатно'), findsOneWidget);
    expect(find.textContaining('Пробный период'), findsOneWidget);
    expect(find.text('Написать в поддержку'), findsOneWidget);
    expect(find.text('Тариф не загружен'), findsNothing);
    await tester.tap(find.byTooltip('Закрыть'));
    await tester.pumpAndSettle();
    await waitFor(tester, sections);

    // The report hands the PDF to whatever app opens one, which is nothing a
    // CI emulator can answer for; that the section is offered is the part
    // this test can honestly assert. Maestro checks the report screen itself.
    final report = find.text('Отчёт расходов');
    await tester.scrollUntilVisible(
      report,
      200,
      scrollable: find.byType(Scrollable).first,
    );
    await tester.pumpAndSettle();
    expect(report.hitTestable(), findsOneWidget);

    await tester.tap(find.text('Обзор'));
    await waitFor(tester, find.text('Обзор объекта'));
    // The team row is below the fold on a phone, and a tap aimed at a widget
    // that is scrolled out of view lands on whatever is drawn there instead.
    await tapVisible(tester, find.text('Команда'));
    await waitFor(tester, find.byType(FloatingActionButton));
    await tester.tap(find.byType(FloatingActionButton));
    await waitFor(tester, find.byType(AlertDialog));
    await tester.tap(find.text('Отмена'));
    await tester.pumpAndSettle();
    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();
    await waitFor(tester, find.text('Обзор объекта'));

    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();
    await waitFor(tester, find.byTooltip('Добавить объект'));

    await tester.tap(find.text('Профиль').last);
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
