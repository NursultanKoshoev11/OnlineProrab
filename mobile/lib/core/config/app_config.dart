class AppConfig {
  static const appName = 'Строй';
  static const privacyPolicyUrl = 'https://stroy.com.kg/privacy/';
  static const accountDeletionUrl = 'https://stroy.com.kg/account-deletion/';

  /// Where a subscription is paid. Payment runs on the website, so the app
  /// has to lead there instead of leaving an expired account with no way out.
  static const billingUrl = 'https://stroy.com.kg/billing/';
  static const apiBaseUrl = String.fromEnvironment(
    'API_BASE_URL',
    defaultValue: 'https://api.stroy.com.kg',
  );
  static const buildMode = String.fromEnvironment(
    'BUILD_MODE',
    defaultValue: 'development',
  );
}
