import 'dart:async';
import 'dart:convert';

import 'package:http/http.dart' as http;
import 'package:online_prorab/core/config/app_config.dart';

/// Where the person is sent to update. The Play link needs the package name
/// and the App Store link the numeric id Apple assigned; neither changes.
const playStoreUrl =
    'https://play.google.com/store/apps/details?id=kg.com.stroy.app';
const appStoreUrl = 'https://apps.apple.com/kg/app/id6827116987';

/// Compares two dotted versions such as "1.0.8" and "1.0.10", returning a
/// negative number, zero or a positive number. Missing parts count as zero,
/// so "1.1" equals "1.1.0", and a build suffix like "+527" is ignored: the
/// stores compare the version name, and the build number moves every release.
///
/// Returns null when either side is not a dotted number. The caller must then
/// let the person in — a typo in the server's configuration should never lock
/// everyone out of the app.
int? compareAppVersions(String left, String right) {
  final leftParts = _parseVersion(left);
  final rightParts = _parseVersion(right);
  if (leftParts == null || rightParts == null) return null;
  final length = leftParts.length > rightParts.length
      ? leftParts.length
      : rightParts.length;
  for (var i = 0; i < length; i++) {
    final a = i < leftParts.length ? leftParts[i] : 0;
    final b = i < rightParts.length ? rightParts[i] : 0;
    if (a != b) return a < b ? -1 : 1;
  }
  return 0;
}

List<int>? _parseVersion(String value) {
  var text = value.trim();
  final build = text.indexOf('+');
  if (build >= 0) text = text.substring(0, build);
  if (text.isEmpty) return null;
  final fields = text.split('.');
  if (fields.length > 4) return null;
  final numbers = <int>[];
  for (final field in fields) {
    final number = int.tryParse(field);
    if (number == null || number < 0) return null;
    numbers.add(number);
  }
  return numbers;
}

/// Asks the API for the oldest release it still serves and reports whether
/// this build is older than that.
///
/// It fails open on purpose. A person with no signal, or a server that is
/// down, must still be able to open the app: the only thing that should ever
/// show the update screen is the server saying, clearly, that this build is
/// too old.
class AppUpdateCheck {
  const AppUpdateCheck({
    required this.installedVersion,
    this.httpClient,
    this.apiBaseUrl = AppConfig.apiBaseUrl,
    this.timeout = const Duration(seconds: 5),
  });

  final String installedVersion;
  final http.Client? httpClient;
  final String apiBaseUrl;
  final Duration timeout;

  Future<bool> updateRequired() async {
    final client = httpClient ?? http.Client();
    try {
      final response = await client
          .get(
            Uri.parse('$apiBaseUrl/api/v1/app/version'),
            headers: const {'Accept': 'application/json'},
          )
          .timeout(timeout);
      if (response.statusCode != 200) return false;
      final body = jsonDecode(response.body);
      if (body is! Map) return false;
      final minimum = body['minimum_supported'];
      if (minimum is! String || minimum.trim().isEmpty) return false;
      final order = compareAppVersions(installedVersion, minimum);
      return order != null && order < 0;
    } catch (_) {
      // Offline, a timeout, malformed JSON, anything: let the person in.
      return false;
    } finally {
      if (httpClient == null) client.close();
    }
  }
}
