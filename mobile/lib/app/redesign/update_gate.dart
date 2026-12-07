part of '../online_prorab_redesign.dart';

/// Replaces the app with a single screen once the server says this build is
/// too old to talk to it.
///
/// The check runs in the background and the app is shown straight away, so a
/// person who opens it on a train sees their work, not a spinner. Only a
/// clear answer from the server — "the oldest release I serve is newer than
/// what you are running" — swaps the screen. Everything else (no signal, a
/// timeout, a server that is down, a version it cannot read) leaves the app
/// exactly as it is.
class _UpdateGate extends StatefulWidget {
  const _UpdateGate({required this.child, required this.offlineDemo});

  final Widget child;
  final bool offlineDemo;

  @override
  State<_UpdateGate> createState() => _UpdateGateState();
}

class _UpdateGateState extends State<_UpdateGate> {
  bool _updateRequired = false;

  @override
  void initState() {
    super.initState();
    unawaited(_check());
  }

  Future<void> _check() async {
    // The demo carries its own data and never reaches the API, so there is
    // nothing for it to be out of date with.
    if (widget.offlineDemo) return;
    try {
      final required = await _askTheServer();
      if (mounted && required) setState(() => _updateRequired = true);
    } catch (_) {
      // Reading the installed version can fail on a platform without the
      // plugin. That is not a reason to stop anyone working.
    }
  }

  Future<bool> _askTheServer() async {
    final info = await PackageInfo.fromPlatform();
    return AppUpdateCheck(installedVersion: info.version).updateRequired();
  }

  @override
  Widget build(BuildContext context) {
    if (!_updateRequired) return widget.child;
    return const _UpdateRequiredScreen();
  }
}

class _UpdateRequiredScreen extends StatelessWidget {
  const _UpdateRequiredScreen();

  Future<void> _openStore() async {
    final url = defaultTargetPlatform == TargetPlatform.iOS
        ? appStoreUrl
        : playStoreUrl;
    await launchUrl(Uri.parse(url), mode: LaunchMode.externalApplication);
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: _surface,
      body: SafeArea(
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 460),
            child: ListView(
              shrinkWrap: true,
              padding: const EdgeInsets.fromLTRB(28, 32, 28, 32),
              children: [
                const Align(
                  alignment: Alignment.centerLeft,
                  child: _BrandWordmark(),
                ),
                const SizedBox(height: 48),
                const Icon(
                  Icons.system_update_outlined,
                  size: 44,
                  color: _brand,
                ),
                const SizedBox(height: 20),
                const Text(
                  'Нужно обновить приложение',
                  style: TextStyle(
                    fontSize: 24,
                    fontWeight: FontWeight.w700,
                    color: _ink,
                  ),
                ),
                const SizedBox(height: 12),
                const Text(
                  'Эта версия больше не работает с сервером. '
                  'Обновите приложение в магазине — данные останутся на месте.',
                  style: TextStyle(fontSize: 15, height: 1.45, color: _muted),
                ),
                const SizedBox(height: 28),
                Semantics(
                  identifier: 'update_required_button',
                  button: true,
                  child: FilledButton(
                    onPressed: _openStore,
                    child: const Text('Обновить'),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
