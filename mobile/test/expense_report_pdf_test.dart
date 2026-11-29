import 'dart:convert';

import 'package:flutter/services.dart' show rootBundle;
import 'package:flutter_test/flutter_test.dart';
import 'package:pdf/pdf.dart' show TtfParser;
import 'package:online_prorab/features/projects/project_data_repositories.dart';
import 'package:online_prorab/features/projects/project_repository.dart';
import 'package:online_prorab/features/reports/expense_report_pdf.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test('the bundled font can draw Kyrgyz letters and punctuation', () async {
    // The font used to be a 137-character subset: Kyrgyz letters and marks
    // like / % ? « » were simply missing, and a missing glyph is drawn with
    // zero width, so neighbouring characters printed on top of each other.
    final data = await rootBundle.load('assets/fonts/NotoSans-Regular.ttf');
    final parsed = TtfParser(data);
    for (final character in 'ӨөҮүҢңЁё/%?«»—№'.split('')) {
      expect(
        parsed.charToGlyphIndexMap[character.runes.first] ?? 0,
        greaterThan(0),
        reason: 'no glyph for "$character"',
      );
    }
  });

  test('builds a Cyrillic PDF with current project expenses', () async {
    final project = RemoteProject(
      id: 'project-1',
      name: 'Дом на Иссык-Куле',
      address: 'Чолпон-Ата',
      status: 'active',
      coverFileId: '',
      startDate: '2026-09-01',
    );
    final costs = [
      RemoteCostItem(
        id: 'cost-1',
        projectId: project.id,
        title: 'Цемент',
        amount: 12500,
        category: 'materials',
        currency: 'KGS',
        vendor: 'Поставщик',
        spentAt: '2026-09-06',
      ),
    ];

    final bytes = await buildExpenseReportPdf(
      project: project,
      costs: costs,
      generatedAt: DateTime(2026, 9, 7, 10, 30),
    );

    expect(utf8.decode(bytes.take(4).toList()), '%PDF');
    expect(bytes.length, greaterThan(1000));
  });
}
