// Shared waits for the tests that drive the real app on a device.
//
// `pumpAndSettle` is the wrong tool right after `app.main()`. It returns as
// soon as no frame is scheduled, and because main() is asynchronous — it
// initialises Crashlytics before `runApp` — that moment can arrive before
// there is any widget tree at all. A test that then looks for a screen finds
// nothing and fails for reasons that have nothing to do with the app. So
// every test here waits for something it can actually see.
import 'package:flutter_test/flutter_test.dart';

/// Pumps frames until [finder] matches, then asserts it matched exactly once.
Future<void> waitFor(
  WidgetTester tester,
  Finder finder, {
  Duration timeout = const Duration(seconds: 20),
}) async {
  final deadline = DateTime.now().add(timeout);
  while (finder.evaluate().isEmpty && DateTime.now().isBefore(deadline)) {
    await tester.pump(const Duration(milliseconds: 250));
  }
  expect(finder, findsOneWidget);
}

/// Pumps frames until [finder] matches nothing.
Future<void> waitUntilGone(
  WidgetTester tester,
  Finder finder, {
  Duration timeout = const Duration(seconds: 20),
}) async {
  final deadline = DateTime.now().add(timeout);
  while (finder.evaluate().isNotEmpty && DateTime.now().isBefore(deadline)) {
    await tester.pump(const Duration(milliseconds: 250));
  }
  expect(finder, findsNothing);
}

/// Waits for a freshly started app to reach its login screen.
///
/// The timeout is generous because this covers the whole cold start on a CI
/// emulator: the engine, the plugins, and a Firebase setup that may be
/// waiting on a network that is not there.
Future<void> waitForLoginScreen(WidgetTester tester) async {
  await tester.pump(const Duration(milliseconds: 500));
  await waitFor(
    tester,
    find.text('Получить код'),
    timeout: const Duration(seconds: 45),
  );
}

/// Goes back, and waits until the screen being left has really gone.
///
/// `handlePopRoute` only asks. The screen keeps running its exit animation,
/// and the one underneath is already in the tree, so a finder matches it while
/// the leaving screen still covers it — and the tap that follows lands on the
/// wrong screen. [leavingScreen] must match something only the screen being
/// left has; its disappearance is the proof.
Future<void> popUntilGone(WidgetTester tester, Finder leavingScreen) async {
  await tester.binding.handlePopRoute();
  await tester.pumpAndSettle();
  await waitUntilGone(tester, leavingScreen);
}

/// Scrolls [finder] into view before tapping it. Flutter's own `tap` aims at
/// the widget's centre whether or not that point is on screen.
Future<void> tapVisible(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.tap(finder);
  await tester.pumpAndSettle();
}
