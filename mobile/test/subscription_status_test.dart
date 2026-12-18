import 'package:flutter_test/flutter_test.dart';
import 'package:online_prorab/services/subscription_status.dart';

void main() {
  const payload = {
    'plan': 'standard',
    'status': 'active',
    'ends_at': '2027-01-10T12:00:00Z',
    'max_invited_members': 7,
  };

  test('the current plan and member limit come from the server', () {
    final subscription = SubscriptionStatus.fromJson(payload);
    expect(subscription.plan, 'standard');
    expect(subscription.maxMembers, 7);
    expect(subscription.endsAt, DateTime.utc(2027, 1, 10, 12));
    expect(subscription.hasAccess, isTrue);
    expect(
      SubscriptionStatus.fromJson({
        ...payload,
        'plan': 'trial',
        'status': 'trialing',
        'max_invited_members': 0,
      }).hasAccess,
      isTrue,
    );
  });

  test('inactive accounts never show a current entitlement', () {
    for (final status in ['expired', 'canceled', 'past_due']) {
      expect(
        SubscriptionStatus.fromJson({...payload, 'status': status}).hasAccess,
        isFalse,
      );
    }
  });

  test('invalid or incomplete subscription data cannot become a trial', () {
    for (final data in [
      null,
      [],
      {},
      {...payload, 'plan': 'other'},
      {...payload, 'status': null},
      {...payload, 'status': 'unknown'},
      {...payload, 'ends_at': ''},
      {...payload, 'max_invited_members': -1},
    ]) {
      expect(() => SubscriptionStatus.fromJson(data), throwsFormatException);
    }
  });
}
