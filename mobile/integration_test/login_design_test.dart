// The login screen on a real device: every number it must refuse, and the
// message it shows for each. The rules themselves have unit tests; what this
// one proves is that the message reaches the screen the person is looking at.
//
// No server is needed — the shape of the number is checked before any request
// goes out — so this runs on any booted device or simulator.
//
// It also doubles as the screenshot source for the login screens. Screenshots
// need a `flutter drive` driver to collect them, and SCREENSHOT_PREFIX is how
// the screenshot workflow asks for them; without it the test simply asserts.
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:online_prorab/main.dart' as app;

const _screenshotPrefix = String.fromEnvironment('SCREENSHOT_PREFIX');

void main() {
  final binding = IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets('the login screen refuses every number that cannot get an SMS', (
    tester,
  ) async {
    // Firebase setup precedes runApp, and session restoration can outlive the
    // first frame. An idle animation queue alone does not mean login is ready.
    await app.main();
    final submit = find.text('Получить код');
    final deadline = DateTime.now().add(const Duration(seconds: 45));
    while (submit.evaluate().isEmpty && DateTime.now().isBefore(deadline)) {
      await tester.pump(const Duration(milliseconds: 250));
    }
    expect(submit, findsOneWidget);
    await tester.pumpAndSettle();

    var surfaceConverted = false;
    Future<void> capture(String name) async {
      if (_screenshotPrefix.isEmpty) return;
      if (!surfaceConverted) {
        await binding.convertFlutterSurfaceToImage();
        surfaceConverted = true;
      }
      await tester.pumpAndSettle();
      await binding.takeScreenshot('$_screenshotPrefix$name');
    }

    await capture('11-login');

    Future<void> submitNumber(String? phone) async {
      if (phone != null) {
        await tester.enterText(find.byType(TextField).first, phone);
        await tester.pumpAndSettle();
      }
      await tester.ensureVisible(submit);
      await tester.pumpAndSettle();
      await tester.tap(submit);
      await tester.pumpAndSettle();
    }

    // The field starts at the country code alone, so the first thing anyone
    // who taps too early sees is the digit count.
    await submitNumber(null);
    expect(find.text('После +996 нужно девять цифр'), findsOneWidget);
    await capture('12-login-validation');

    // A Bishkek landline has the same nine digits as a mobile number and no
    // way to receive the code, and saying "неверный номер" would leave the
    // person guessing which part to fix.
    await submitNumber('+996312881234');
    expect(find.text('Это городской номер, нужен мобильный'), findsOneWidget);

    // Codes are sent to Kyrgyz numbers only, so a foreign one is named as
    // such rather than silently failing to deliver.
    await submitNumber('+79991234567');
    expect(find.textContaining('Только номера Кыргызстана'), findsOneWidget);

    expect(tester.takeException(), isNull);

    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pumpAndSettle();
  });
}
