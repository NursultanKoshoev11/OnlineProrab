part of '../online_prorab_redesign.dart';

class _CreateExpenseSheet extends StatefulWidget {
  const _CreateExpenseSheet({
    required this.projectId,
    required this.repository,
    required this.fileRepository,
    this.initial,
  });
  final String projectId;
  final CostItemRepository repository;
  final ProjectFileRepository fileRepository;
  final RemoteCostItem? initial;

  @override
  State<_CreateExpenseSheet> createState() => _CreateExpenseSheetState();
}

class _CreateExpenseSheetState extends State<_CreateExpenseSheet> {
  final _title = TextEditingController();
  final _amount = TextEditingController();
  final _description = TextEditingController();
  DateTime _spentAt = DateTime.now();
  _ReceiptFile? _receiptFile;
  final _expenseKey = newWriteKey();
  RemoteCostItem? _savedExpense;
  String? _receiptKey;
  String? _uploadedReceiptId;
  int? _percent;
  bool _busy = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    final initial = widget.initial;
    if (initial == null) return;
    _title.text = initial.title;
    _amount.text = initial.amount.toStringAsFixed(2);
    _description.text = initial.description;
    final spentAt = DateTime.tryParse(initial.spentAt);
    if (spentAt != null) _spentAt = spentAt;
  }

  @override
  void dispose() {
    _title.dispose();
    _amount.dispose();
    _description.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final insets = MediaQuery.viewInsetsOf(context);
    final height = (MediaQuery.sizeOf(context).height - insets.bottom) * .86;
    return SafeArea(
      top: false,
      child: AnimatedPadding(
        duration: const Duration(milliseconds: 180),
        padding: EdgeInsets.only(bottom: insets.bottom),
        child: SizedBox(
          height: height.clamp(180.0, 700.0),
          child: Column(
            children: [
              Expanded(
                child: ListView(
                  padding: const EdgeInsets.fromLTRB(24, 0, 24, 20),
                  children: [
                    Text(
                      widget.initial == null && _savedExpense == null
                          ? 'Добавить расход'
                          : 'Изменить расход',
                      style: const TextStyle(
                        fontSize: 24,
                        fontWeight: FontWeight.w600,
                        color: _ink,
                      ),
                    ),
                    const SizedBox(height: 24),
                    const Text(
                      'Название',
                      style: TextStyle(fontWeight: FontWeight.w600),
                    ),
                    const SizedBox(height: 8),
                    TextField(
                      controller: _title,
                      enabled: !_busy,
                      textCapitalization: TextCapitalization.sentences,
                      textInputAction: TextInputAction.next,
                      decoration: const InputDecoration(
                        hintText: 'Например: Цемент М500',
                      ),
                    ),
                    const SizedBox(height: 20),
                    const Text(
                      'Сумма',
                      style: TextStyle(fontWeight: FontWeight.w600),
                    ),
                    const SizedBox(height: 8),
                    TextField(
                      controller: _amount,
                      enabled: !_busy,
                      keyboardType: const TextInputType.numberWithOptions(
                        decimal: true,
                      ),
                      decoration: const InputDecoration(
                        hintText: '0',
                        suffixText: 'сом',
                      ),
                    ),
                    const SizedBox(height: 20),
                    const Text(
                      'Описание',
                      style: TextStyle(fontWeight: FontWeight.w600),
                    ),
                    const SizedBox(height: 8),
                    TextField(
                      controller: _description,
                      enabled: !_busy,
                      textCapitalization: TextCapitalization.sentences,
                      minLines: 3,
                      maxLines: 5,
                      decoration: const InputDecoration(
                        hintText:
                            'Например: доставка и разгрузка материала на объекте',
                      ),
                    ),
                    const SizedBox(height: 20),
                    const Text(
                      'Чек',
                      style: TextStyle(fontWeight: FontWeight.w600),
                    ),
                    const SizedBox(height: 8),
                    OutlinedButton.icon(
                      onPressed: _busy ? null : _pickReceipt,
                      icon: const Icon(Icons.attach_file_rounded, size: 20),
                      label: Text(
                        _receiptFile?.name ??
                            ((widget.initial?.receiptFileId.isNotEmpty ?? false)
                                ? 'Заменить прикреплённый чек'
                                : 'Прикрепить фото или PDF'),
                      ),
                    ),
                    if (_receiptFile != null) ...[
                      const SizedBox(height: 6),
                      Text(
                        _fileSize(_receiptFile!.size),
                        style: const TextStyle(color: _muted, fontSize: 12),
                      ),
                    ],
                    const SizedBox(height: 20),
                    const Text(
                      'Дата',
                      style: TextStyle(fontWeight: FontWeight.w600),
                    ),
                    const SizedBox(height: 8),
                    InkWell(
                      borderRadius: BorderRadius.circular(8),
                      onTap: _busy ? null : _pickSpentAt,
                      child: InputDecorator(
                        decoration: const InputDecoration(
                          prefixIcon: Icon(Icons.calendar_today_outlined),
                        ),
                        child: Text(_displayDate(_spentAt)),
                      ),
                    ),
                  ],
                ),
              ),
              Container(
                padding: const EdgeInsets.fromLTRB(24, 12, 24, 12),
                decoration: const BoxDecoration(
                  color: Colors.white,
                  border: Border(top: BorderSide(color: _line)),
                ),
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    if (_error != null)
                      Padding(
                        padding: const EdgeInsets.only(bottom: 8),
                        child: Text(
                          _error!,
                          style: const TextStyle(color: Color(0xFFB3261E)),
                        ),
                      ),
                    FilledButton(
                      onPressed: _busy ? null : _save,
                      child: _busy && _percent != null
                          ? Text(_uploadLabel(_percent))
                          : _busy
                          ? const SizedBox(
                              width: 22,
                              height: 22,
                              child: CircularProgressIndicator(
                                strokeWidth: 2,
                                color: Colors.white,
                              ),
                            )
                          : Text(
                              _savedExpense != null
                                  ? 'Повторить сохранение чека'
                                  : widget.initial == null
                                  ? 'Сохранить расход'
                                  : 'Сохранить изменения',
                            ),
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Future<void> _pickSpentAt() async {
    final today = DateTime.now();
    final firstDate = _spentAt.isBefore(DateTime(2000))
        ? _spentAt
        : DateTime(2000);
    final lastDate = _spentAt.isAfter(today) ? _spentAt : today;
    final selected = await showDatePicker(
      context: context,
      initialDate: _spentAt,
      firstDate: firstDate,
      lastDate: lastDate,
    );
    if (selected != null && mounted) setState(() => _spentAt = selected);
  }

  Future<void> _pickReceipt() async {
    final source = await showModalBottomSheet<_ReceiptSource>(
      context: context,
      showDragHandle: true,
      builder: (context) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            ListTile(
              leading: const Icon(Icons.photo_library_outlined),
              title: const Text('Выбрать фото'),
              subtitle: const Text('Из галереи устройства'),
              onTap: () => Navigator.of(context).pop(_ReceiptSource.photo),
            ),
            ListTile(
              leading: const Icon(Icons.insert_drive_file_outlined),
              title: const Text('Выбрать файл'),
              subtitle: const Text('Чек или PDF из файлов устройства'),
              onTap: () => Navigator.of(context).pop(_ReceiptSource.file),
            ),
            const SizedBox(height: 8),
          ],
        ),
      ),
    );
    if (source == null || !mounted) return;

    try {
      final _ReceiptFile file;
      if (source == _ReceiptSource.photo) {
        // Re-encoded to JPEG at a sane size: a full-resolution phone photo is
        // often over the 10 MB upload limit, and HEIC is not accepted at all.
        final image = await ImagePicker().pickImage(
          source: ImageSource.gallery,
          maxWidth: 2560,
          maxHeight: 2560,
          imageQuality: 85,
        );
        if (!mounted || image == null) return;
        file = _ReceiptFile(
          name: image.name,
          size: await image.length(),
          path: image.path,
        );
      } else {
        final result = await FilePicker.pickFiles(
          type: FileType.custom,
          allowedExtensions: const ['pdf', 'jpg', 'jpeg', 'png', 'webp'],
        );
        if (!mounted || result.isEmpty) return;
        final picked = result.single;
        final path = picked.path;
        if (path == null || path.isEmpty) {
          _toast(context, 'Выбранный файл недоступен');
          return;
        }
        file = _ReceiptFile(
          name: picked.name,
          size: picked.lengthSync() ?? await picked.length(),
          path: path,
        );
      }
      if (!mounted) return;
      if (file.path.isEmpty) {
        _toast(context, 'Выбранный файл недоступен');
        return;
      }
      setState(() {
        _receiptFile = file;
        _receiptKey = newWriteKey();
        _uploadedReceiptId = null;
      });
    } catch (_) {
      if (mounted) _toast(context, 'Не удалось выбрать чек');
    }
  }

  Future<void> _save() async {
    final amount = _parseMoneyInput(_amount.text);
    if (_title.text.trim().isEmpty ||
        amount == null ||
        !_isValidMoney(amount, allowZero: false)) {
      // Shown inside the sheet: a snackbar would appear behind it.
      setState(() => _error = 'Введите название и корректную сумму');
      return;
    }
    if (_busy) return;
    setState(() {
      _error = null;
      _percent = null;
      _busy = true;
    });
    try {
      final initial = widget.initial;
      var item =
          _savedExpense ??
          (initial == null
              ? await widget.repository.create(
                  requestKey: _expenseKey,
                  projectId: widget.projectId,
                  title: _title.text.trim(),
                  amount: amount,
                  description: _description.text.trim(),
                  spentAt: _apiDate(_spentAt),
                )
              : await widget.repository.update(
                  costItemId: initial.id,
                  title: _title.text.trim(),
                  amount: amount,
                  description: _description.text.trim(),
                  spentAt: _apiDate(_spentAt),
                  receiptFileId: initial.receiptFileId,
                ));
      final receiptFile = _receiptFile;
      if (receiptFile != null) {
        // A failed receipt upload must not create a second expense on retry.
        _savedExpense = item;
        final path = receiptFile.path;
        if (path.isEmpty) {
          throw const ApiException(400, 'Выбранный чек недоступен');
        }
        try {
          _uploadedReceiptId ??= (await widget.fileRepository.upload(
            projectId: widget.projectId,
            kind: 'receipt',
            filePath: path,
            fileName: receiptFile.name,
            uploadKey: _receiptKey,
            onProgress: (value) {
              if (mounted && _busy) setState(() => _percent = value);
            },
          )).id;
          if (_uploadedReceiptId!.isEmpty) {
            _uploadedReceiptId = null;
            throw const ApiException(500, 'Сервер не вернул файл чека');
          }
          item = await widget.repository.update(
            costItemId: item.id,
            title: _title.text.trim(),
            amount: amount,
            description: _description.text.trim(),
            spentAt: _apiDate(_spentAt),
            receiptFileId: _uploadedReceiptId,
          );
        } catch (error) {
          if (mounted) {
            setState(() {
              _error =
                  'Расход уже создан. Не удалось сохранить изменения с чеком. ${_errorText(error)}';
            });
          }
          return;
        }
      }
      if (mounted) Navigator.of(context).pop(item);
    } catch (error) {
      if (mounted) setState(() => _error = _errorText(error));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }
}

enum _ReceiptSource { photo, file }

class _ReceiptFile {
  const _ReceiptFile({
    required this.name,
    required this.size,
    required this.path,
  });

  final String name;
  final int size;
  final String path;
}
