import 'dart:async';

import 'package:flutter/material.dart';
import 'package:online_prorab/services/kyrgyz_phone.dart';
import 'package:online_prorab/app/online_prorab_theme.dart';
import 'package:online_prorab/features/projects/project_team_repository.dart';
import 'package:online_prorab/services/api_error_messages.dart';
import 'package:online_prorab/services/realtime_service.dart';

class ProjectTeamScreen extends StatefulWidget {
  const ProjectTeamScreen({
    required this.projectId,
    required this.repository,
    this.canManage = true,
    this.embedded = false,
    this.openInviteOnLoad = false,
    this.realtime,
    super.key,
  });

  final String projectId;
  final ProjectTeamRepository repository;
  final bool embedded;
  final bool canManage;
  final bool openInviteOnLoad;
  final RealtimeService? realtime;

  @override
  State<ProjectTeamScreen> createState() => _ProjectTeamScreenState();
}

class _ProjectTeamScreenState extends State<ProjectTeamScreen> {
  late Future<List<RemoteProjectMember>> membersFuture;
  bool _actionInProgress = false;
  List<PendingProjectInvite> _pendingInvites = const [];
  final Set<String> _inviteCancelling = {};
  StreamSubscription<RealtimeEvent>? _realtimeSubscription;
  Timer? _realtimeReloadDebounce;

  @override
  void initState() {
    super.initState();
    membersFuture = widget.repository.listMembers(widget.projectId);
    _loadPendingInvites();
    _realtimeSubscription = widget.realtime?.events
        .where((event) => event.projectId == widget.projectId)
        .listen((_) => _scheduleRealtimeRefresh());
    if (widget.openInviteOnLoad && widget.canManage) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _inviteMember();
      });
    }
  }

  @override
  void dispose() {
    _realtimeReloadDebounce?.cancel();
    _realtimeSubscription?.cancel();
    super.dispose();
  }

  Future<void> _loadPendingInvites() async {
    if (!widget.canManage) return;
    try {
      final invites = await widget.repository.listPendingInvites(
        widget.projectId,
      );
      if (mounted) setState(() => _pendingInvites = invites);
    } catch (_) {
      // The member list is the important part of this screen.
    }
  }

  Future<void> _cancelInvite(PendingProjectInvite invite) async {
    if (_inviteCancelling.contains(invite.id)) return;
    setState(() => _inviteCancelling.add(invite.id));
    try {
      await widget.repository.cancelInvite(invite.id);
      if (!mounted) return;
      setState(
        () => _pendingInvites = _pendingInvites
            .where((item) => item.id != invite.id)
            .toList(),
      );
      _showTeamMessage(context, 'Приглашение отменено');
    } catch (error) {
      if (mounted) _showTeamMessage(context, _friendlyTeamError(error));
    } finally {
      if (mounted) setState(() => _inviteCancelling.remove(invite.id));
    }
  }

  void _scheduleRealtimeRefresh() {
    _realtimeReloadDebounce?.cancel();
    _realtimeReloadDebounce = Timer(const Duration(milliseconds: 180), () {
      if (mounted) _refresh();
    });
  }

  Future<void> _refresh() async {
    unawaited(_loadPendingInvites());
    final future = widget.repository.listMembers(widget.projectId);
    setState(() {
      membersFuture = future;
    });
    try {
      await future;
    } catch (_) {
      // FutureBuilder owns the error state; refresh callbacks should settle
      // without producing an unhandled exception.
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: widget.embedded
          ? null
          : AppBar(
              centerTitle: true,
              title: const Text('Команда'),
              actions: [
                IconButton(
                  tooltip: 'Обновить',
                  onPressed: _refresh,
                  icon: const Icon(Icons.refresh_rounded),
                ),
                const SizedBox(width: 6),
              ],
            ),
      body: FutureBuilder<List<RemoteProjectMember>>(
        future: membersFuture,
        builder: (context, snapshot) {
          if (snapshot.connectionState != ConnectionState.done) {
            return const Center(child: CircularProgressIndicator());
          }
          if (snapshot.hasError) {
            return _TeamErrorState(
              message: _friendlyTeamError(snapshot.error),
              onRetry: _refresh,
            );
          }
          final members = snapshot.data ?? const <RemoteProjectMember>[];
          return RefreshIndicator(
            onRefresh: _refresh,
            child: ListView(
              physics: const AlwaysScrollableScrollPhysics(),
              padding: const EdgeInsets.fromLTRB(20, 8, 20, 110),
              children: [
                Text(
                  'Команда объекта',
                  style: const TextStyle(
                    fontSize: 30,
                    height: 1.05,
                    fontWeight: FontWeight.w700,
                    letterSpacing: -0.6,
                  ),
                ),
                const SizedBox(height: 6),
                Text(
                  '${members.length} ${_memberWord(members.length)}',
                  style: Theme.of(context).textTheme.bodySmall,
                ),
                const SizedBox(height: 22),
                if (_pendingInvites.isNotEmpty) ...[
                  const Text(
                    'Ожидают ответа',
                    style: TextStyle(fontWeight: FontWeight.w700),
                  ),
                  const SizedBox(height: 4),
                  const Text(
                    'Приглашение занимает место в тарифе, пока его не приняли. '
                    'Отмените, если номер указан неверно.',
                    style: TextStyle(fontSize: 12, color: Color(0xFF6B7A6E)),
                  ),
                  const SizedBox(height: 10),
                  ..._pendingInvites.map(
                    (invite) => Card(
                      margin: const EdgeInsets.only(bottom: 10),
                      child: ListTile(
                        leading: const Icon(Icons.schedule_rounded),
                        title: Text(invite.phone),
                        subtitle: Text('Роль: ${_roleLabel(invite.role)}'),
                        trailing: _inviteCancelling.contains(invite.id)
                            ? const SizedBox(
                                width: 20,
                                height: 20,
                                child: CircularProgressIndicator(
                                  strokeWidth: 2,
                                ),
                              )
                            : TextButton(
                                onPressed: () => _cancelInvite(invite),
                                child: const Text('Отменить'),
                              ),
                      ),
                    ),
                  ),
                  const SizedBox(height: 18),
                ],
                if (members.isEmpty)
                  const _TeamEmptyState()
                else
                  ...members.map(
                    (member) => Padding(
                      padding: const EdgeInsets.only(bottom: 10),
                      child: _ProjectMemberCard(
                        member: member,
                        onChangeRole:
                            !widget.canManage || member.role == 'owner'
                            ? null
                            : () => _changeRole(member),
                        onRemove: !widget.canManage || member.role == 'owner'
                            ? null
                            : () => _removeMember(member),
                      ),
                    ),
                  ),
              ],
            ),
          );
        },
      ),
      floatingActionButton: widget.canManage
          ? FloatingActionButton.extended(
              elevation: 0,
              backgroundColor: OnlineProrabColors.primary,
              foregroundColor: Colors.white,
              onPressed: _actionInProgress ? null : _inviteMember,
              icon: const Icon(Icons.person_add_alt_1_rounded),
              label: const Text(
                'Добавить участника',
                style: TextStyle(fontWeight: FontWeight.w700),
              ),
            )
          : null,
    );
  }

  Future<void> _inviteMember() async {
    final result = await showDialog<ProjectInviteInput>(
      context: context,
      builder: (_) => const ProjectInviteDialog(),
    );
    if (result == null) return;

    setState(() => _actionInProgress = true);
    try {
      final invite = await widget.repository.invite(
        projectId: widget.projectId,
        phone: result.phone,
        role: result.role,
      );
      if (!mounted) return;
      // The server answers the same way for registered and new numbers, so
      // the screen must not claim either case.
      final tokenMessage = invite.inviteToken.isEmpty
          ? ''
          : '\n\nТокен для тестового режима: ${invite.inviteToken}';
      await showDialog<void>(
        context: context,
        builder: (dialogContext) => AlertDialog(
          actionsAlignment: MainAxisAlignment.end,
          actionsOverflowButtonSpacing: 4,
          actionsPadding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
          buttonPadding: const EdgeInsets.symmetric(horizontal: 4),
          title: const Text('Приглашение отправлено'),
          content: Text(
            'Пользователь с этим номером увидит приглашение в STROY и получит доступ к объекту с ролью «${_roleLabel(result.role)}», когда примет его.$tokenMessage',
          ),
          actions: [
            FilledButton(
              onPressed: () => Navigator.of(dialogContext).pop(),
              child: const Text('Готово'),
            ),
          ],
        ),
      );
      await _refresh();
    } catch (error) {
      if (!mounted) return;
      _showTeamMessage(context, _friendlyTeamError(error));
    } finally {
      if (mounted) setState(() => _actionInProgress = false);
    }
  }

  Future<void> _changeRole(RemoteProjectMember member) async {
    final role = await showDialog<String>(
      context: context,
      builder: (_) => RoleSelectionDialog(currentRole: member.role),
    );
    if (role == null || role == member.role) return;
    try {
      await widget.repository.updateRole(
        projectId: widget.projectId,
        userId: member.userId,
        role: role,
      );
      await _refresh();
    } catch (error) {
      if (!mounted) return;
      _showTeamMessage(context, _friendlyTeamError(error));
    }
  }

  Future<void> _removeMember(RemoteProjectMember member) async {
    final name = member.name.isEmpty ? member.phone : member.name;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        actionsAlignment: MainAxisAlignment.end,
        actionsOverflowButtonSpacing: 4,
        actionsPadding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
        buttonPadding: const EdgeInsets.symmetric(horizontal: 4),
        title: const Text('Удалить участника?'),
        content: Text('$name будет удалён из команды этого объекта.'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogContext).pop(false),
            child: const Text('Отмена'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(dialogContext).pop(true),
            child: const Text('Удалить'),
          ),
        ],
      ),
    );
    if (confirmed != true) return;

    try {
      await widget.repository.removeMember(
        projectId: widget.projectId,
        userId: member.userId,
      );
      await _refresh();
    } catch (error) {
      if (!mounted) return;
      _showTeamMessage(context, _friendlyTeamError(error));
    }
  }
}

class ProjectInviteInput {
  const ProjectInviteInput({required this.phone, required this.role});

  final String phone;
  final String role;
}

class ProjectInviteDialog extends StatefulWidget {
  const ProjectInviteDialog({super.key});

  @override
  State<ProjectInviteDialog> createState() => _ProjectInviteDialogState();
}

class _ProjectInviteDialogState extends State<ProjectInviteDialog> {
  final phoneController = TextEditingController(text: '+996');
  String role = 'worker';
  String? error;

  @override
  void dispose() {
    phoneController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      actionsAlignment: MainAxisAlignment.end,
      actionsOverflowButtonSpacing: 4,
      actionsPadding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
      buttonPadding: const EdgeInsets.symmetric(horizontal: 4),
      title: const Text('Добавить участника'),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          TextField(
            controller: phoneController,
            keyboardType: TextInputType.phone,
            decoration: const InputDecoration(
              labelText: 'Мобильный номер',
              hintText: kyrgyzPhoneHint,
              prefixIcon: Icon(Icons.phone_outlined),
            ),
          ),
          const SizedBox(height: 12),
          DropdownButtonFormField<String>(
            initialValue: role,
            decoration: const InputDecoration(labelText: 'Роль'),
            items: const [
              DropdownMenuItem(
                value: 'manager',
                child: Text('Прораб / менеджер'),
              ),
              DropdownMenuItem(value: 'worker', child: Text('Рабочий')),
              DropdownMenuItem(value: 'viewer', child: Text('Наблюдатель')),
            ],
            onChanged: (value) => setState(() => role = value ?? 'worker'),
          ),
          if (error != null) ...[
            const SizedBox(height: 12),
            Text(error!, style: const TextStyle(color: Colors.redAccent)),
          ],
        ],
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('Отмена'),
        ),
        FilledButton(
          onPressed: () {
            // An invitation is only worth sending if the invitee can log
            // in, and logging in needs an SMS: the same rule as the login
            // screen, checked here so the dialog can say what is wrong.
            final phone = normalizeKyrgyzPhone(phoneController.text);
            final phoneError = kyrgyzPhoneError(phone);
            if (phoneError != null) {
              setState(() => error = phoneError);
              return;
            }
            Navigator.of(
              context,
            ).pop(ProjectInviteInput(phone: phone, role: role));
          },
          child: const Text('Пригласить'),
        ),
      ],
    );
  }
}

class RoleSelectionDialog extends StatefulWidget {
  const RoleSelectionDialog({required this.currentRole, super.key});

  final String currentRole;

  @override
  State<RoleSelectionDialog> createState() => _RoleSelectionDialogState();
}

class _RoleSelectionDialogState extends State<RoleSelectionDialog> {
  late String role;

  @override
  void initState() {
    super.initState();
    role = widget.currentRole;
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      actionsAlignment: MainAxisAlignment.end,
      actionsOverflowButtonSpacing: 4,
      actionsPadding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
      buttonPadding: const EdgeInsets.symmetric(horizontal: 4),
      title: const Text('Изменить роль'),
      content: DropdownButtonFormField<String>(
        initialValue: role,
        decoration: const InputDecoration(labelText: 'Роль'),
        items: const [
          DropdownMenuItem(value: 'manager', child: Text('Прораб / менеджер')),
          DropdownMenuItem(value: 'worker', child: Text('Рабочий')),
          DropdownMenuItem(value: 'viewer', child: Text('Наблюдатель')),
        ],
        onChanged: (value) => setState(() => role = value ?? role),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('Отмена'),
        ),
        FilledButton(
          onPressed: () => Navigator.of(context).pop(role),
          child: const Text('Сохранить'),
        ),
      ],
    );
  }
}

class _ProjectMemberCard extends StatelessWidget {
  const _ProjectMemberCard({
    required this.member,
    required this.onChangeRole,
    required this.onRemove,
  });

  final RemoteProjectMember member;
  final VoidCallback? onChangeRole;
  final VoidCallback? onRemove;

  @override
  Widget build(BuildContext context) {
    final name = member.name.isEmpty ? member.phone : member.name;
    final initial = name.trim().isEmpty ? '?' : name.trim()[0].toUpperCase();
    return Card(
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
        child: Row(
          children: [
            CircleAvatar(
              radius: 23,
              backgroundColor: OnlineProrabColors.mint,
              child: Text(
                initial,
                style: const TextStyle(
                  color: OnlineProrabColors.primary,
                  fontWeight: FontWeight.w600,
                ),
              ),
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    name,
                    style: const TextStyle(fontWeight: FontWeight.w700),
                  ),
                  const SizedBox(height: 4),
                  Text(
                    member.name.isEmpty
                        ? _roleLabel(member.role)
                        : '${member.phone} • ${_roleLabel(member.role)}',
                    style: Theme.of(context).textTheme.bodySmall,
                  ),
                ],
              ),
            ),
            if (onChangeRole != null || onRemove != null)
              PopupMenuButton<String>(
                onSelected: (value) {
                  if (value == 'role') onChangeRole?.call();
                  if (value == 'remove') onRemove?.call();
                },
                itemBuilder: (_) => [
                  if (onChangeRole != null)
                    const PopupMenuItem(
                      value: 'role',
                      child: Text('Изменить роль'),
                    ),
                  if (onRemove != null)
                    const PopupMenuItem(
                      value: 'remove',
                      child: Text('Удалить из команды'),
                    ),
                ],
              ),
          ],
        ),
      ),
    );
  }
}

class _TeamEmptyState extends StatelessWidget {
  const _TeamEmptyState();

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 34),
      decoration: BoxDecoration(
        color: OnlineProrabColors.surface,
        borderRadius: BorderRadius.circular(16),
        border: Border.all(color: OnlineProrabColors.border),
      ),
      child: Column(
        children: [
          const Icon(
            Icons.groups_2_outlined,
            size: 46,
            color: OnlineProrabColors.primary,
          ),
          const SizedBox(height: 14),
          Text(
            'Участников пока нет',
            style: Theme.of(context).textTheme.titleLarge,
          ),
          const SizedBox(height: 6),
          Text(
            'Добавьте прораба, рабочих или наблюдателей.',
            textAlign: TextAlign.center,
            style: Theme.of(context).textTheme.bodySmall,
          ),
        ],
      ),
    );
  }
}

class _TeamErrorState extends StatelessWidget {
  const _TeamErrorState({required this.message, required this.onRetry});

  final String message;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(28),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const Icon(
              Icons.cloud_off_outlined,
              size: 48,
              color: OnlineProrabColors.textMuted,
            ),
            const SizedBox(height: 14),
            Text(
              'Не удалось загрузить команду',
              style: Theme.of(context).textTheme.titleLarge,
            ),
            const SizedBox(height: 7),
            Text(
              message,
              textAlign: TextAlign.center,
              style: Theme.of(context).textTheme.bodySmall,
            ),
            const SizedBox(height: 16),
            FilledButton.icon(
              onPressed: onRetry,
              icon: const Icon(Icons.refresh_rounded),
              label: const Text('Повторить'),
            ),
          ],
        ),
      ),
    );
  }
}

String _roleLabel(String role) {
  switch (role.toLowerCase()) {
    case 'owner':
      return 'Владелец';
    case 'manager':
      return 'Прораб / менеджер';
    case 'worker':
      return 'Рабочий';
    case 'viewer':
      return 'Наблюдатель';
    default:
      return role;
  }
}

String _memberWord(int count) {
  final mod10 = count % 10;
  final mod100 = count % 100;
  if (mod10 == 1 && mod100 != 11) return 'участник';
  if (mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14)) {
    return 'участника';
  }
  return 'участников';
}

void _showTeamMessage(BuildContext context, String message) {
  ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(message)));
}

String _friendlyTeamError(Object? error) {
  // One mapping for the whole app: the backend's own Russian text explains
  // which limit was reached, where a bare "403" used to claim the owner had
  // no rights on their own project.
  return localizedApiError(error);
}
