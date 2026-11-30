part of '../online_prorab_redesign.dart';

class _ProjectsScreen extends StatefulWidget {
  const _ProjectsScreen({required this.session, required this.deps});

  final SessionData session;
  final _Dependencies deps;

  @override
  State<_ProjectsScreen> createState() => _ProjectsScreenState();
}

class _ProjectsScreenState extends State<_ProjectsScreen> {
  final _search = TextEditingController();
  bool _showArchived = false;
  late Future<List<RemoteProject>> _future;

  /// The last list that loaded. A refresh keeps showing it, so a realtime
  /// event or a pull-to-refresh never blanks the screen under the user.
  List<RemoteProject>? _loaded;
  List<IncomingProjectInvite> _invites = const [];
  final Set<String> _inviteActions = {};
  StreamSubscription<RealtimeEvent>? _realtimeSubscription;
  StreamSubscription<void>? _reconnectSubscription;
  StreamSubscription<Map<String, String>>? _pushOpenSubscription;
  Timer? _realtimeReloadDebounce;

  @override
  void initState() {
    super.initState();
    _future = widget.deps.projectRepository.listProjects(
      includeArchived: _showArchived,
    );
    unawaited(
      _future
          .then((projects) {
            if (mounted) setState(() => _loaded = projects);
          })
          .catchError((Object _) {
            // The FutureBuilder renders the error state for the first load.
          }),
    );
    _loadInvites();
    _realtimeSubscription = widget.deps.realtimeService.events.listen((_) {
      _scheduleRealtimeReload();
    });
    // Missed events are not replayed, so a reconnect has to reload. Subscribed
    // once here: doing it inside the event handler leaked a listener, and the
    // closure it held, for every event the screen ever received.
    _reconnectSubscription = widget.deps.realtimeService.reconnected.listen(
      (_) => _scheduleRealtimeReload(),
    );
    // Tapping a notification — an invitation above all — must show the thing
    // it was about, not the list as it was before.
    _pushOpenSubscription = widget
        .deps
        .pushNotificationService
        .openedNotifications
        .listen((data) => unawaited(_handleOpenedNotification(data)));
  }

  /// Lands a tapped notification on what it was about.
  ///
  /// The list is reloaded either way, because an invitation appears there. An
  /// expense notification also opens its project, which is what the user
  /// tapped for — but only while they are still on the list: pushing a screen
  /// over a form they are filling in would throw their work away.
  Future<void> _handleOpenedNotification(Map<String, String> data) async {
    await _reload();
    if (!mounted) return;
    if (data['type'] != 'cost_item_created') return;
    final projectId = (data['project_id'] ?? '').trim();
    if (projectId.isEmpty) return;
    if (!(ModalRoute.of(context)?.isFirst ?? false)) return;
    RemoteProject? found;
    for (final project in _loaded ?? const <RemoteProject>[]) {
      if (project.id == projectId) {
        found = project;
        break;
      }
    }
    final target = found;
    if (target == null) return;
    await Navigator.of(context).push(
      MaterialPageRoute(
        builder: (_) => _ProjectWorkspace(
          project: target,
          deps: widget.deps,
          session: widget.session,
        ),
      ),
    );
  }

  @override
  void dispose() {
    _realtimeReloadDebounce?.cancel();
    _realtimeSubscription?.cancel();
    _reconnectSubscription?.cancel();
    _pushOpenSubscription?.cancel();
    _search.dispose();
    super.dispose();
  }

  void _scheduleRealtimeReload() {
    _realtimeReloadDebounce?.cancel();
    _realtimeReloadDebounce = Timer(const Duration(milliseconds: 180), () {
      if (mounted) _reload();
    });
  }

  Future<void> _loadInvites() async {
    try {
      final invites = await widget.deps.teamRepository.listIncomingInvites();
      if (mounted) setState(() => _invites = invites);
    } catch (_) {
      // Invitations are optional on this screen; the project list still works.
    }
  }

  Future<void> _decideInvite(IncomingProjectInvite invite, bool accept) async {
    setState(() => _inviteActions.add(invite.id));
    try {
      if (accept) {
        await widget.deps.teamRepository.acceptIncomingInvite(invite.id);
      } else {
        await widget.deps.teamRepository.declineIncomingInvite(invite.id);
      }
      if (!mounted) return;
      setState(() {
        _invites = _invites.where((item) => item.id != invite.id).toList();
      });
      _toast(
        context,
        accept
            ? 'Вы присоединились к объекту «${invite.projectName}»'
            : 'Приглашение отклонено',
      );
      if (accept) await _reload();
    } catch (error) {
      if (mounted) _toast(context, _errorText(error));
      await _loadInvites();
    } finally {
      if (mounted) setState(() => _inviteActions.remove(invite.id));
    }
  }

  Widget _inviteCard(IncomingProjectInvite invite) {
    final busy = _inviteActions.contains(invite.id);
    final from = invite.invitedByName.trim().isEmpty
        ? ''
        : '${invite.invitedByName.trim()} приглашает вас. ';
    return Card(
      margin: const EdgeInsets.only(bottom: 12),
      color: _brandSoft,
      elevation: 0,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 14, 16, 8),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              'Приглашение в объект «${invite.projectName}»',
              style: const TextStyle(fontSize: 15, fontWeight: FontWeight.w700),
            ),
            const SizedBox(height: 4),
            Text('$fromРоль: ${_roleLabel(invite.role)}'),
            const SizedBox(height: 4),
            Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: [
                TextButton(
                  onPressed: busy ? null : () => _decideInvite(invite, false),
                  child: const Text('Отклонить'),
                ),
                const SizedBox(width: 8),
                FilledButton(
                  style: FilledButton.styleFrom(backgroundColor: _brand),
                  onPressed: busy ? null : () => _decideInvite(invite, true),
                  child: const Text('Принять'),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }

  Future<void> _reload() async {
    unawaited(_loadInvites());
    final future = widget.deps.projectRepository.listProjects(
      includeArchived: _showArchived,
    );
    setState(() {
      _future = future;
    });
    try {
      final projects = await future;
      if (mounted) setState(() => _loaded = projects);
    } catch (_) {
      // FutureBuilder displays the error state; refresh callbacks should not
      // surface a second unhandled exception.
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: SafeArea(
        bottom: false,
        child: Column(
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(24, 16, 16, 12),
              child: Row(
                children: [
                  const _BrandWordmark(),
                  const Spacer(),
                  IconButton(
                    tooltip: 'Профиль',
                    onPressed: _showProfile,
                    icon: const Icon(Icons.account_circle_outlined),
                  ),
                ],
              ),
            ),
            Expanded(
              child: FutureBuilder<List<RemoteProject>>(
                future: _future,
                builder: (context, snapshot) {
                  final cached = _loaded;
                  if (snapshot.connectionState != ConnectionState.done &&
                      cached == null) {
                    return const Center(
                      child: CircularProgressIndicator(color: _brand),
                    );
                  }
                  if (snapshot.hasError && cached == null) {
                    return _ErrorView(
                      message: _errorText(snapshot.error),
                      retry: _reload,
                    );
                  }
                  final all =
                      snapshot.data ?? cached ?? const <RemoteProject>[];
                  final query = _search.text.trim().toLowerCase();
                  final hasArchived = all.any(
                    (project) => project.status.toLowerCase() == 'archived',
                  );
                  final sourceEmpty = _showArchived
                      ? !hasArchived
                      : all.isEmpty;
                  final projects = all.where((project) {
                    final archived = project.status.toLowerCase() == 'archived';
                    final matchesArchive = _showArchived ? archived : !archived;
                    return matchesArchive &&
                        (query.isEmpty ||
                            project.name.toLowerCase().contains(query) ||
                            project.address.toLowerCase().contains(query));
                  }).toList();
                  return RefreshIndicator(
                    onRefresh: _reload,
                    color: _brand,
                    child: ListView(
                      padding: const EdgeInsets.fromLTRB(24, 16, 24, 32),
                      children: [
                        _PageHeader(
                          title: _showArchived ? 'Архив объектов' : 'Объекты',
                          subtitle: _showArchived
                              ? 'Завершённые проекты'
                              : 'Ваше рабочее пространство',
                          action: !_showArchived
                              ? IconButton.filled(
                                  style: IconButton.styleFrom(
                                    backgroundColor: _brand,
                                    foregroundColor: Colors.white,
                                    minimumSize: const Size(48, 48),
                                  ),
                                  tooltip: 'Добавить объект',
                                  onPressed: _createProject,
                                  icon: const Icon(Icons.add_rounded, size: 23),
                                )
                              : null,
                        ),
                        const SizedBox(height: 16),
                        if (!_showArchived) ..._invites.map(_inviteCard),
                        TextField(
                          controller: _search,
                          onChanged: (_) => setState(() {}),
                          decoration: InputDecoration(
                            hintText: 'Поиск объектов',
                            prefixIcon: const Icon(Icons.search_rounded),
                            suffixIcon: _search.text.isEmpty
                                ? null
                                : IconButton(
                                    tooltip: 'Очистить поиск объектов',
                                    icon: const Icon(Icons.close_rounded),
                                    onPressed: () {
                                      FocusScope.of(context).unfocus();
                                      setState(_search.clear);
                                    },
                                  ),
                            fillColor: Colors.white,
                            border: const OutlineInputBorder(
                              borderRadius: BorderRadius.all(
                                Radius.circular(11),
                              ),
                              borderSide: BorderSide.none,
                            ),
                            enabledBorder: const OutlineInputBorder(
                              borderRadius: BorderRadius.all(
                                Radius.circular(11),
                              ),
                              borderSide: BorderSide.none,
                            ),
                            focusedBorder: const OutlineInputBorder(
                              borderRadius: BorderRadius.all(
                                Radius.circular(11),
                              ),
                              borderSide: BorderSide(color: _brand, width: 1.5),
                            ),
                          ),
                        ),
                        const SizedBox(height: 10),
                        Align(
                          alignment: Alignment.centerLeft,
                          child: FilterChip(
                            selected: _showArchived,
                            label: const Text('Архивные объекты'),
                            avatar: const Icon(Icons.archive_outlined),
                            showCheckmark: false,
                            backgroundColor: Colors.transparent,
                            selectedColor: _brandSoft,
                            side: const BorderSide(color: _line),
                            shape: RoundedRectangleBorder(
                              borderRadius: BorderRadius.circular(10),
                            ),
                            visualDensity: VisualDensity.compact,
                            onSelected: _toggleArchived,
                          ),
                        ),
                        const SizedBox(height: 24),
                        Row(
                          children: [
                            Expanded(
                              child: Text(
                                _showArchived ? 'В архиве' : 'Текущие проекты',
                                style: const TextStyle(
                                  fontSize: 13,
                                  color: _muted,
                                  fontWeight: FontWeight.w500,
                                ),
                              ),
                            ),
                            Text(
                              '${projects.length}',
                              style: const TextStyle(
                                color: _muted,
                                fontSize: 13,
                              ),
                            ),
                          ],
                        ),
                        const SizedBox(height: 12),
                        if (projects.isEmpty)
                          _EmptyCard(
                            icon: Icons.home_work_outlined,
                            title: sourceEmpty
                                ? (_showArchived
                                      ? 'Архив пуст'
                                      : 'Пока нет объектов')
                                : 'Ничего не найдено',
                            message: sourceEmpty
                                ? (_showArchived
                                      ? 'Здесь появятся объекты, которые вы архивировали.'
                                      : 'Нажмите «+», чтобы создать первый объект.')
                                : 'Попробуйте изменить поисковый запрос.',
                          )
                        else
                          ...List.generate(projects.length, (index) {
                            final project = projects[index];
                            return _ProjectCard(
                              project: project,
                              apiClient: widget.deps.apiClient,
                              showDivider: index < projects.length - 1,
                              onTap: () => Navigator.of(context).push(
                                MaterialPageRoute(
                                  builder: (_) => _ProjectWorkspace(
                                    project: project,
                                    deps: widget.deps,
                                    session: widget.session,
                                  ),
                                ),
                              ),
                              onEdit: () => _editProject(project),
                            );
                          }),
                      ],
                    ),
                  );
                },
              ),
            ),
          ],
        ),
      ),
      bottomNavigationBar: Theme(
        data: Theme.of(context).copyWith(
          navigationBarTheme: NavigationBarThemeData(
            height: 68,
            backgroundColor: Colors.white,
            indicatorColor: _brandSoft,
            iconTheme: WidgetStateProperty.resolveWith<IconThemeData?>(
              (states) => IconThemeData(
                color: states.contains(WidgetState.selected) ? _brand : _muted,
              ),
            ),
            labelTextStyle: WidgetStateProperty.resolveWith(
              (states) => TextStyle(
                color: states.contains(WidgetState.selected) ? _ink : _muted,
                fontSize: 12,
                fontWeight: states.contains(WidgetState.selected)
                    ? FontWeight.w700
                    : FontWeight.w500,
              ),
            ),
          ),
        ),
        child: NavigationBar(
          selectedIndex: 0,
          onDestinationSelected: (index) {
            if (index == 1) _showProfile();
          },
          destinations: const [
            NavigationDestination(
              icon: Icon(Icons.home_work_outlined),
              selectedIcon: Icon(Icons.home_work_rounded),
              label: 'Объекты',
            ),
            NavigationDestination(
              icon: Icon(Icons.person_outline_rounded),
              selectedIcon: Icon(Icons.person_rounded),
              label: 'Профиль',
            ),
          ],
        ),
      ),
    );
  }

  Future<void> _createProject() async {
    final created = await Navigator.of(context).push<bool>(
      MaterialPageRoute(
        builder: (_) => _ProjectForm(
          repository: widget.deps.projectRepository,
          fileRepository: widget.deps.fileRepository,
        ),
      ),
    );
    if (created == true) await _reload();
  }

  Future<void> _toggleArchived(bool value) async {
    setState(() => _showArchived = value);
    await _reload();
  }

  Future<void> _editProject(RemoteProject project) async {
    final updated = await Navigator.of(context).push<RemoteProject>(
      MaterialPageRoute(
        builder: (_) => _ProjectForm(
          repository: widget.deps.projectRepository,
          fileRepository: widget.deps.fileRepository,
          initial: project,
        ),
      ),
    );
    if (updated != null) await _reload();
  }

  Future<void> _showProfile() async {
    final openSubscription = await showModalBottomSheet<bool>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (context) => SafeArea(
        child: SingleChildScrollView(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(20, 4, 20, 24),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                const Text(
                  'Профиль',
                  style: TextStyle(fontSize: 24, fontWeight: FontWeight.w700),
                ),
                const SizedBox(height: 14),
                _InfoRow(
                  icon: Icons.phone_outlined,
                  title: widget.session.phone,
                  subtitle: 'Текущий аккаунт',
                ),
                const SizedBox(height: 16),
                ListTile(
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.workspace_premium_outlined),
                  title: const Text('Подписка'),
                  subtitle: const Text('Текущий план и доступ'),
                  trailing: const Icon(Icons.chevron_right_rounded),
                  onTap: () => Navigator.of(context).pop(true),
                ),
                ListTile(
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.privacy_tip_outlined),
                  title: const Text('Политика конфиденциальности'),
                  trailing: const Icon(Icons.open_in_new_rounded, size: 18),
                  onTap: _openPrivacyPolicy,
                ),
                const Divider(height: 20),
                OverflowBar(
                  alignment: MainAxisAlignment.end,
                  spacing: 8,
                  overflowAlignment: OverflowBarAlignment.end,
                  overflowSpacing: 4,
                  children: [
                    TextButton.icon(
                      style: TextButton.styleFrom(
                        foregroundColor: _muted,
                        minimumSize: const Size(0, 48),
                        padding: const EdgeInsets.symmetric(horizontal: 10),
                      ),
                      onPressed: () async {
                        Navigator.of(context).pop();
                        await widget.deps.authRepository.signOut();
                      },
                      icon: const Icon(Icons.logout_rounded, size: 18),
                      label: const Text('Выйти'),
                    ),
                    TextButton.icon(
                      style: TextButton.styleFrom(
                        foregroundColor: Colors.redAccent,
                        minimumSize: const Size(0, 48),
                        padding: const EdgeInsets.symmetric(horizontal: 10),
                      ),
                      onPressed: _deleteAccount,
                      icon: const Icon(Icons.delete_outline_rounded, size: 18),
                      label: const Text('Удалить аккаунт'),
                    ),
                  ],
                ),
              ],
            ),
          ),
        ),
      ),
    );

    if (openSubscription == true && mounted) {
      await Navigator.of(context).push<void>(
        MaterialPageRoute(
          builder: (_) => _SubscriptionScreen(apiClient: widget.deps.apiClient),
        ),
      );
    }
  }

  Future<void> _openPrivacyPolicy() async {
    try {
      final opened = await launchUrl(
        Uri.parse(AppConfig.privacyPolicyUrl),
        mode: LaunchMode.externalApplication,
      );
      if (!opened && mounted) _toast(context, 'Не удалось открыть страницу.');
    } catch (_) {
      if (mounted) _toast(context, 'Не удалось открыть страницу.');
    }
  }

  Future<void> _deleteAccount() async {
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

    Navigator.of(context).pop();
    showDialog<void>(
      context: context,
      barrierDismissible: false,
      builder: (_) => const Center(child: CircularProgressIndicator()),
    );
    try {
      await widget.deps.authRepository.deleteAccount();
    } catch (error) {
      if (!mounted) return;
      Navigator.of(context).pop();
      _toast(context, _errorText(error));
    }
  }
}
