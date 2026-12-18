/// Missing data must never turn into a local trial.
class SubscriptionStatus {
  const SubscriptionStatus._(
    this.plan,
    this.status,
    this.endsAt,
    this.maxMembers,
  );

  final String plan;
  final String status;
  final DateTime endsAt;
  final int maxMembers;

  bool get hasAccess => status == 'active' || status == 'trialing';

  factory SubscriptionStatus.fromJson(Object? data) {
    if (data is! Map) throw const FormatException('Нет данных о подписке');
    final plan = data['plan'];
    final status = data['status'];
    final endsAt = DateTime.tryParse(data['ends_at']?.toString() ?? '');
    final limit = data['max_invited_members'];
    if (plan is! String ||
        !const {'trial', 'standard', 'max'}.contains(plan) ||
        status is! String ||
        !const {
          'trialing',
          'active',
          'expired',
          'past_due',
          'canceled',
        }.contains(status) ||
        endsAt == null ||
        limit is! int ||
        limit < 0) {
      throw const FormatException('Не удалось прочитать данные о подписке');
    }
    return SubscriptionStatus._(plan, status, endsAt, limit);
  }
}
