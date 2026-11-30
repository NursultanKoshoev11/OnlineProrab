class AppConfig {
  static const appName = 'Строй';
  static const privacyPolicyUrl = 'https://stroy.com.kg/privacy/';
  static const accountDeletionUrl = 'https://stroy.com.kg/account-deletion/';
  // No billing URL on purpose: App Store Review 3.1.1 and Google Play's
  // Payments policy forbid pointing customers from inside the app at a
  // checkout outside the store's own billing. The website keeps the payment
  // page; the app must not link to it.
  static const apiBaseUrl = String.fromEnvironment(
    'API_BASE_URL',
    defaultValue: 'https://api.stroy.com.kg',
  );
  static const buildMode = String.fromEnvironment(
    'BUILD_MODE',
    defaultValue: 'development',
  );
}
