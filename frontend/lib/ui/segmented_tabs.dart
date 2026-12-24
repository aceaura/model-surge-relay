import 'package:flutter/material.dart';

import '../theme.dart';

class SegmentedTabItem {
  const SegmentedTabItem({required this.label, this.key});

  final String label;
  final Key? key;
}

class SegmentedTabs extends StatelessWidget {
  const SegmentedTabs({
    super.key,
    required this.items,
    required this.selectedIndex,
    required this.onSelected,
  });

  final List<SegmentedTabItem> items;
  final int selectedIndex;
  final ValueChanged<int> onSelected;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      children: [
        for (var index = 0; index < items.length; index++)
          _SegmentedTab(
            key: items[index].key,
            label: items[index].label,
            selected: selectedIndex == index,
            onTap: () => onSelected(index),
            primary: t.primary,
            primarySoft: t.primarySoft,
            primaryInk: t.primaryInk,
            border: t.border,
            dim: t.dim,
          ),
      ],
    );
  }
}

class _SegmentedTab extends StatelessWidget {
  const _SegmentedTab({
    super.key,
    required this.label,
    required this.selected,
    required this.onTap,
    required this.primary,
    required this.primarySoft,
    required this.primaryInk,
    required this.border,
    required this.dim,
  });

  final String label;
  final bool selected;
  final VoidCallback onTap;
  final Color primary;
  final Color primarySoft;
  final Color primaryInk;
  final Color border;
  final Color dim;

  @override
  Widget build(BuildContext context) {
    return Semantics(
      button: true,
      selected: selected,
      child: InkWell(
        borderRadius: BorderRadius.circular(8),
        onTap: onTap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
          decoration: BoxDecoration(
            color: selected ? primarySoft : Colors.transparent,
            border: Border.all(color: selected ? primary : border),
            borderRadius: BorderRadius.circular(8),
          ),
          child: Text(
            label,
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
              color: selected ? primaryInk : dim,
            ),
          ),
        ),
      ),
    );
  }
}
