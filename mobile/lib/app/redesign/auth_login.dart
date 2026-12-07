part of '../online_prorab_redesign.dart';

class _LoginScreen extends StatefulWidget {
  const _LoginScreen({required this.deps, required this.onAuthenticated});

  final _Dependencies deps;
  final ValueChanged<SessionData> onAuthenticated;

  @override
  State<_LoginScreen> createState() => _LoginScreenState();
}

class _LoginScreenState extends State<_LoginScreen> {
  final _phone = TextEditingController(text: '+996');
  final _code = TextEditingController();
  bool _requested = false;

  /// Seconds left before another code may be requested. The server refuses a
  /// second code within 45 seconds, and without a visible countdown the only
  /// way out of a wrong or expired code was to guess.
  int _resendIn = 0;
  Timer? _resendTimer;
  bool _busy = false;
  String? _error;
  String? _devCode;

  @override
  void dispose() {
    _resendTimer?.cancel();
    _phone.dispose();
    _code.dispose();
    super.dispose();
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
              padding: const EdgeInsets.fromLTRB(28, 40, 28, 32),
              children: [
                const Align(
                  alignment: Alignment.centerLeft,
                  child: _BrandWordmark(),
                ),
                const SizedBox(height: 64),
                const Text(
                  'Каждый объект.\nКаждая деталь.',
                  textAlign: TextAlign.left,
                  style: TextStyle(
                    fontSize: 36,
                    fontWeight: FontWeight.w700,
                    color: _ink,
                  ),
                ),
                const SizedBox(height: 24),
                Text(
                  _requested
                      ? 'Введите код из SMS'
                      : 'Войдите в рабочее пространство',
                  textAlign: TextAlign.left,
                  style: const TextStyle(
                    fontSize: 16,
                    fontWeight: FontWeight.w600,
                    color: _ink,
                  ),
                ),
                const SizedBox(height: 8),
                Text(
                  _requested
                      ? 'Мы отправили 6-значный код на указанный номер.'
                      : 'Расходы, документы и команда ваших объектов — в одном месте.',
                  textAlign: TextAlign.left,
                  style: const TextStyle(
                    fontSize: 14,
                    height: 1.4,
                    color: _muted,
                  ),
                ),
                const SizedBox(height: 38),
                Semantics(
                  identifier: 'login_phone_input',
                  child: TextField(
                    controller: _phone,
                    keyboardType: TextInputType.phone,
                    enabled: !_busy && !_requested,
                    decoration: const InputDecoration(
                      labelText: 'Мобильный номер Кыргызстана',
                      prefixIcon: Icon(Icons.phone_outlined),
                    ),
                  ),
                ),
                if (_requested) ...[
                  const SizedBox(height: 12),
                  Semantics(
                    identifier: 'login_code_input',
                    child: TextField(
                      controller: _code,
                      keyboardType: TextInputType.number,
                      enabled: !_busy,
                      autofocus: true,
                      maxLength: 6,
                      decoration: const InputDecoration(
                        labelText: 'Код из SMS',
                        counterText: '',
                        prefixIcon: Icon(Icons.lock_outline),
                      ),
                    ),
                  ),
                  if (_devCode != null) ...[
                    const SizedBox(height: 10),
                    Container(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 14,
                        vertical: 12,
                      ),
                      decoration: BoxDecoration(
                        color: _brandSoft,
                        borderRadius: BorderRadius.circular(14),
                      ),
                      child: Row(
                        children: [
                          const Icon(Icons.developer_mode, color: _brand),
                          const SizedBox(width: 10),
                          Expanded(
                            child: Text(
                              'Код для разработки: $_devCode',
                              style: const TextStyle(
                                color: _ink,
                                fontWeight: FontWeight.w700,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ],
                ],
                if (_error != null) ...[
                  const SizedBox(height: 12),
                  Text(
                    _error!,
                    textAlign: TextAlign.left,
                    style: const TextStyle(color: Colors.redAccent),
                  ),
                ],
                const SizedBox(height: 18),
                Semantics(
                  identifier: _requested
                      ? 'login_submit_button'
                      : 'login_request_code_button',
                  button: true,
                  child: FilledButton(
                    onPressed: _busy ? null : _submit,
                    child: _busy
                        ? const SizedBox(
                            width: 20,
                            height: 20,
                            child: CircularProgressIndicator(
                              strokeWidth: 2,
                              color: Colors.white,
                            ),
                          )
                        : Text(_requested ? 'Войти' : 'Получить код'),
                  ),
                ),
                if (_requested) ...[
                  const SizedBox(height: 10),
                  TextButton(
                    onPressed: _busy || _resendIn > 0 ? null : _resendCode,
                    child: Text(
                      _resendIn > 0
                          ? 'Отправить код снова через $_resendIn с'
                          : 'Отправить код снова',
                    ),
                  ),
                  TextButton(
                    onPressed: _busy
                        ? null
                        : () => setState(() {
                            _requested = false;
                            _code.clear();
                            _error = null;
                            _devCode = null;
                          }),
                    child: const Text('Изменить номер'),
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }

  void _startResendCountdown() {
    _resendTimer?.cancel();
    setState(() => _resendIn = 45);
    _resendTimer = Timer.periodic(const Duration(seconds: 1), (timer) {
      if (!mounted) {
        timer.cancel();
        return;
      }
      setState(() => _resendIn = _resendIn > 0 ? _resendIn - 1 : 0);
      if (_resendIn == 0) timer.cancel();
    });
  }

  Future<void> _resendCode() async {
    final phone = normalizeKyrgyzPhone(_phone.text);
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final devCode = await widget.deps.authRepository.requestCode(phone);
      if (!mounted) return;
      setState(() {
        _code.clear();
        _devCode = !kReleaseMode || widget.deps.offlineDemo ? devCode : null;
      });
      _startResendCountdown();
    } catch (error) {
      if (mounted) setState(() => _error = _errorText(error));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _submit() async {
    final phone = normalizeKyrgyzPhone(_phone.text);
    // The server has the final say on which operator blocks can receive an
    // SMS; this only catches what the app can be sure of, so an obvious
    // mistake does not cost a request.
    final shapeError = kyrgyzPhoneError(phone);
    if (shapeError != null) {
      setState(() => _error = shapeError);
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      if (!_requested) {
        final devCode = await widget.deps.authRepository.requestCode(phone);
        if (!mounted) return;
        setState(() {
          _requested = true;
          // Never surface a server-provided SMS code in release builds; the
          // offline demo uses a fixed, non-secret code.
          _devCode = !kReleaseMode || widget.deps.offlineDemo ? devCode : null;
        });
        _startResendCountdown();
        return;
      }
      if (_code.text.trim().length != 6) {
        setState(() => _error = 'Введите 6-значный код');
        return;
      }
      final session = await widget.deps.authRepository.verifyCode(
        phone,
        _code.text.trim(),
      );
      if (!mounted) return;
      widget.onAuthenticated(session);
    } catch (error) {
      if (mounted) setState(() => _error = _errorText(error));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }
}
