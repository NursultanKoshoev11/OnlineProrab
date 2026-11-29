part of '../online_prorab_redesign.dart';

class _SubscriptionScreen extends StatefulWidget {
  const _SubscriptionScreen({
    this.project,
    this.members = const [],
    this.requiredRenewal = false,
    this.onSubscriptionRenewed,
    this.onSignOut,
    this.onDeleteAccount,
    required this.apiClient,
  });

  final RemoteProject? project;
  final List<RemoteProjectMember> members;
  final bool requiredRenewal;
  final VoidCallback? onSubscriptionRenewed;

  /// Account exits shown on the lockout screen: an expired account must still
  /// be able to sign out and delete itself (App Store 5.1.1(v), Google Play
  /// account deletion policy).
  final Future<void> Function()? onSignOut;
  final Future<void> Function()? onDeleteAccount;
  final ApiClient apiClient;

  @override
  State<_SubscriptionScreen> createState() => _SubscriptionScreenState();
}

class _SubscriptionScreenState extends State<_SubscriptionScreen>
    with WidgetsBindingObserver {
  String _currentPlan = 'trial';
  String _currentStatus = 'trialing';
  DateTime? _subscriptionEndsAt;
  int? _maxInvitedMembers;
  bool _statusLoaded = false;
  String? _statusError;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    unawaited(_loadCurrentSubscription());
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) {
      // The account can be paid in the browser while this screen is open.
      // Refresh from the backend when the app returns to the foreground.
      unawaited(_loadCurrentSubscription());
    }
  }

  Future<void> _loadCurrentSubscription() async {
    try {
      final data = await widget.apiClient.getJson(
        '/api/v1/subscriptions/status',
      );
      if (!mounted || data is! Map) return;
      final plan = data['plan']?.toString();
      final status = data['status']?.toString();
      final endsAt = DateTime.tryParse(data['ends_at']?.toString() ?? '');
      final maxMembers = (data['max_invited_members'] as num?)?.toInt();
      if (plan == 'trial' || plan == 'standard' || plan == 'max') {
        setState(() {
          _currentPlan = plan!;
          _currentStatus = status ?? 'trialing';
          _subscriptionEndsAt = endsAt;
          _maxInvitedMembers = maxMembers;
          _statusLoaded = true;
          _statusError = null;
        });
        if (widget.requiredRenewal &&
            (status == 'active' || status == 'trialing')) {
          widget.onSubscriptionRenewed?.call();
        }
      }
    } catch (error) {
      // Never present the trial defaults as if they were this account's plan:
      // say the data could not be loaded instead.
      if (mounted) {
        setState(() => _statusError = localizedApiError(error));
      }
    }
  }

  int get _participantCount => widget.members
      .where((member) => member.role.trim().toLowerCase() != 'owner')
      .length;

  /// Limits come from /subscriptions/status; the fixed numbers here are only a
  /// fallback for the moment before the first response arrives, so a plan
  /// change on the server can no longer leave the screen lying.
  int _participantLimitFor(String plan) => switch (plan) {
    'trial' => 0,
    'max' => 20,
    _ => 5,
  };

  int get _currentParticipantLimit =>
      _maxInvitedMembers ?? _participantLimitFor(_currentPlan);

  String _planTitle(String plan) => switch (plan) {
    'max' => 'Максимальный',
    'standard' => 'Стандартный',
    _ => 'Пробный период',
  };

  String _formatDate(DateTime value) {
    final date = value.toLocal();
    final day = date.day.toString().padLeft(2, '0');
    final month = date.month.toString().padLeft(2, '0');
    return '$day.$month.${date.year}';
  }

  int? get _daysRemaining {
    final endsAt = _subscriptionEndsAt;
    if (endsAt == null) return null;
    final seconds = endsAt.difference(DateTime.now()).inSeconds;
    if (seconds <= 0) return 0;
    return (seconds + Duration.secondsPerDay - 1) ~/ Duration.secondsPerDay;
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: Text(widget.requiredRenewal ? 'Доступ к аккаунту' : 'Подписка'),
        actions: widget.requiredRenewal
            ? const []
            : [
                IconButton(
                  tooltip: 'Закрыть',
                  onPressed: () => Navigator.of(context).pop(),
                  icon: const Icon(Icons.close_rounded),
                ),
              ],
      ),
      body: ListView(
        padding: const EdgeInsets.fromLTRB(20, 8, 20, 40),
        children: [
          Text(
            widget.project?.name.trim().isNotEmpty == true
                ? widget.project!.name
                : 'Подписка аккаунта',
            style: const TextStyle(
              color: _ink,
              fontSize: 26,
              fontWeight: FontWeight.w700,
              height: 1.08,
            ),
          ),
          const SizedBox(height: 7),
          Text(
            widget.requiredRenewal
                ? 'Срок действия подписки закончился. Доступ к рабочему пространству приостановлен.'
                : 'Текущий статус подписки и доступ команды.',
            style: const TextStyle(color: _muted, fontSize: 13, height: 1.4),
          ),
          const SizedBox(height: 18),
          _buildCurrentSubscriptionCard(),
          const SizedBox(height: 14),
          _buildPaymentActions(),
          if (widget.requiredRenewal &&
              (widget.onSignOut != null || widget.onDeleteAccount != null)) ...[
            const SizedBox(height: 18),
            _buildAccountExits(),
          ],
        ],
      ),
    );
  }

  Future<void> _openBilling() async {
    try {
      final opened = await launchUrl(
        Uri.parse(AppConfig.billingUrl),
        mode: LaunchMode.externalApplication,
      );
      if (!opened && mounted) {
        _toast(context, 'Не удалось открыть страницу оплаты.');
      }
    } catch (_) {
      if (mounted) _toast(context, 'Не удалось открыть страницу оплаты.');
    }
  }

  /// An expired account used to be offered only sign-out and deletion. Payment
  /// happens on the website, and support has to stay reachable precisely when
  /// the plan has lapsed.
  Widget _buildPaymentActions() {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        FilledButton.icon(
          onPressed: _openBilling,
          icon: const Icon(Icons.credit_card_rounded, size: 18),
          label: Text(
            _currentStatus == 'active'
                ? 'Продлить подписку'
                : 'Оплатить подписку',
          ),
        ),
        const SizedBox(height: 8),
        OutlinedButton.icon(
          onPressed: () {
            Navigator.of(context).push(
              MaterialPageRoute(
                builder: (_) => _SupportScreen(apiClient: widget.apiClient),
              ),
            );
          },
          icon: const Icon(Icons.support_agent_rounded, size: 18),
          label: const Text('Написать в поддержку'),
        ),
        const SizedBox(height: 6),
        const Text(
          'Оплата проходит на сайте stroy.com.kg: вход по номеру телефона, '
          'оплата картой или через банковское приложение.',
          style: TextStyle(color: _muted, fontSize: 11, height: 1.4),
        ),
      ],
    );
  }

  bool _accountActionInProgress = false;

  Widget _buildAccountExits() {
    return OverflowBar(
      alignment: MainAxisAlignment.end,
      spacing: 8,
      overflowAlignment: OverflowBarAlignment.end,
      overflowSpacing: 4,
      children: [
        if (widget.onSignOut != null)
          TextButton.icon(
            style: TextButton.styleFrom(
              foregroundColor: _muted,
              minimumSize: const Size(0, 48),
              padding: const EdgeInsets.symmetric(horizontal: 10),
            ),
            onPressed: _accountActionInProgress ? null : _signOut,
            icon: const Icon(Icons.logout_rounded, size: 18),
            label: const Text('Выйти'),
          ),
        if (widget.onDeleteAccount != null)
          TextButton.icon(
            style: TextButton.styleFrom(
              foregroundColor: Colors.redAccent,
              minimumSize: const Size(0, 48),
              padding: const EdgeInsets.symmetric(horizontal: 10),
            ),
            onPressed: _accountActionInProgress ? null : _deleteAccount,
            icon: const Icon(Icons.delete_outline_rounded, size: 18),
            label: const Text('Удалить аккаунт'),
          ),
      ],
    );
  }

  Future<void> _signOut() async {
    final signOut = widget.onSignOut;
    if (signOut == null) return;
    setState(() => _accountActionInProgress = true);
    try {
      await signOut();
    } catch (error) {
      if (mounted) _toast(context, _errorText(error));
    } finally {
      if (mounted) setState(() => _accountActionInProgress = false);
    }
  }

  Future<void> _deleteAccount() async {
    final deleteAccount = widget.onDeleteAccount;
    if (deleteAccount == null) return;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        actionsAlignment: MainAxisAlignment.end,
        actionsOverflowButtonSpacing: 4,
        actionsPadding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
        buttonPadding: const EdgeInsets.symmetric(horizontal: 4),
        title: const Text('Удалить аккаунт?'),
        content: const Text(
          'Будут удалены профиль, ваши объекты, расходы, отчёты, сессии и загруженные файлы. Это действие нельзя отменить.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogContext).pop(false),
            child: const Text('Отмена'),
          ),
          FilledButton(
            style: FilledButton.styleFrom(backgroundColor: Colors.redAccent),
            onPressed: () => Navigator.of(dialogContext).pop(true),
            child: const Text('Удалить'),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted) return;
    setState(() => _accountActionInProgress = true);
    try {
      await deleteAccount();
    } catch (error) {
      if (mounted) _toast(context, _errorText(error));
    } finally {
      if (mounted) setState(() => _accountActionInProgress = false);
    }
  }

  Widget _buildCurrentSubscriptionCard() {
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(15),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Container(
                  width: 42,
                  height: 42,
                  decoration: BoxDecoration(
                    color: _brandSoft,
                    borderRadius: BorderRadius.circular(13),
                  ),
                  child: const Icon(
                    Icons.workspace_premium_outlined,
                    color: _brand,
                  ),
                ),
                const SizedBox(width: 11),
                Expanded(
                  child: Text(
                    _statusError != null && !_statusLoaded
                        ? 'Тариф не загружен'
                        : _currentStatus == 'expired'
                        ? 'Подписка не активна'
                        : _currentPlan == 'trial'
                        ? '30 дней бесплатно'
                        : _planTitle(_currentPlan),
                    style: const TextStyle(
                      fontSize: 16,
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                ),
                if (widget.project != null && _statusLoaded)
                  Text(
                    '$_participantCount/$_currentParticipantLimit',
                    style: const TextStyle(
                      color: _brand,
                      fontWeight: FontWeight.w600,
                    ),
                  ),
              ],
            ),
            const SizedBox(height: 10),
            Text(
              _statusError != null && !_statusLoaded
                  ? 'Не удалось получить тариф: ${_statusError!}'
                  : _currentStatus == 'expired'
                  ? 'Доступ к функциям рабочего пространства временно ограничен.'
                  : _currentPlan == 'trial'
                  ? 'Пробный период: 1 объект, участников добавить нельзя.'
                  : 'Доступ команды включён в план «${_planTitle(_currentPlan)}».',
              style: const TextStyle(color: _muted, fontSize: 12, height: 1.4),
            ),
            const SizedBox(height: 6),
            if (_subscriptionEndsAt != null)
              Text(
                _currentStatus == 'expired'
                    ? 'Подписка закончилась ${_formatDate(_subscriptionEndsAt!)}'
                    : 'Действует до ${_formatDate(_subscriptionEndsAt!)}',
                style: TextStyle(
                  color: _currentStatus == 'expired'
                      ? Colors.redAccent
                      : _brand,
                  fontSize: 12,
                  fontWeight: FontWeight.w600,
                ),
              ),
            if (_daysRemaining != null && _currentStatus != 'expired')
              Text(
                _daysRemaining == 0
                    ? 'Срок заканчивается сегодня'
                    : 'Осталось $_daysRemaining дн.',
                style: const TextStyle(color: _muted, fontSize: 11),
              ),
          ],
        ),
      ),
    );
  }
}
