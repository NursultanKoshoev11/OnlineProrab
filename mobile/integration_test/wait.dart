// Shared waits for the tests that drive the real app on a device.
//
// `pumpAndSettle` is the wrong tool right after `app.main()`. It returns as
// soon as no frame is scheduled, and because main() is asynchronous — it
// initialises Crashlytics before `runApp` — that moment can arrive before
// there is any widget tree at all. A test that then looks for a screen finds
// nothing and fails for reasons that have nothing to do with the app. So
// every test here waits for something it can actually see.
import 'package:flutter/material.dart';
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

/// Matches [text] in the app bar — the one place a screen names itself that
/// neither scrolls out of the list nor belongs to a tab nobody is looking at.
///
/// Both matter here. The workspace keeps all four tabs built inside an
/// `IndexedStack`, which hides the other three with an opacity of zero rather
/// than taking them out of the tree, so a plain text finder happily matches a
/// tab that is not on screen. And the headings inside those tabs live in a
/// `ListView`, which unmounts what has scrolled far enough away, so a heading
/// that was there a moment ago stops existing once a tap scrolls past it.
Finder inAppBar(String text) =>
    find.descendant(of: find.byType(AppBar), matching: find.text(text));

/// Takes away any snack bar that is still on screen.
///
/// A snack bar lives in the overlay, above everything the screen draws, and it
/// swallows the taps aimed at whatever it covers: the tap is then reported as
/// landing on the snack bar's own text. The screen underneath is already built,
/// so finders match it and the test looks right while it taps nothing. Asking
/// the messenger to remove it is instant; waiting out the four seconds it shows
/// for would only make the run slower and still race the next action.
Future<void> dismissSnackBars(WidgetTester tester) async {
  final snackBars = find.byType(SnackBar);
  for (var attempt = 0; attempt < 5; attempt++) {
    if (snackBars.evaluate().isEmpty) return;
    ScaffoldMessenger.of(
      tester.element(snackBars.first),
    ).removeCurrentSnackBar();
    await tester.pumpAndSettle();
  }
  expect(snackBars, findsNothing);
}

/// Taps [finder] the way a person would: nothing covering it, and on screen.
///
/// Flutter's own `tap` aims at the widget's centre whether or not that point is
/// visible, and it does not care what is drawn on top of it, so both have to be
/// dealt with first.
Future<void> tapVisible(WidgetTester tester, Finder finder) async {
  await dismissSnackBars(tester);
  await tester.ensureVisible(finder);
  await tester.pump();
  await tester.tap(finder);
  await tester.pump();
}
