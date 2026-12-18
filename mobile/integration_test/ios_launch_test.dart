// Compiling the iOS app proves the code builds. It does not prove the app
// starts: a missing plugin registration, a bad Info.plist key or a crash in
// Firebase setup only shows up on a phone. This test launches the real app on
// an iPhone simulator, with no server it can reach, and checks it arrives at a
// login screen that responds to a tap.
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:online_prorab/main.dart' as app;

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets(
    'the app starts on an iPhone and reaches a working login screen',
    (tester) async {
      await app.main();

      final submit = find.text('Получить код');
      final deadline = DateTime.now().add(const Duration(seconds: 45));
      while (submit.evaluate().isEmpty && DateTime.now().isBefore(deadline)) {
        await tester.pump(const Duration(milliseconds: 250));
      }
      expect(
        submit,
        findsOneWidget,
        reason: 'the app did not reach the login screen after launch',
      );
      expect(find.text('Мобильный номер'), findsAtLeastNWidgets(1));

      // The version floor is served by an API this build cannot reach, and an
      // app that cannot ask must never lock anyone out of their own work.
      expect(find.text('Нужно обновить приложение'), findsNothing);

      // A tap proves the screen is live rather than a frame left on the GPU:
      // the app's own validation has to reject the empty number.
      await tester.tap(submit);
      await tester.pumpAndSettle();
      expect(find.text('После +996 нужно девять цифр'), findsOneWidget);
      expect(tester.takeException(), isNull);

      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pumpAndSettle();
    },
  );
}
