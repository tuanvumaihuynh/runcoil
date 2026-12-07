import { createColumnHelper, tableFeatures, useTable } from "@tanstack/react-table";
import type { ColumnDef, RowData } from "@tanstack/react-table";
import type { KeyboardEvent, MouseEvent, ReactNode } from "react";

import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { cn } from "@/lib/utils";

export const dataTableFeatures = tableFeatures({});

export function createDataTableColumnHelper<TData extends RowData>() {
  return createColumnHelper<typeof dataTableFeatures, TData>();
}

type DataTableProps<TData extends RowData> = {
  // Keep columns and data stable between renders (module scope or memoized).
  columns: readonly ColumnDef<typeof dataTableFeatures, TData, any>[];
  data: TData[];
  loading?: boolean;
  emptyMessage: ReactNode;
  /** Opens a row from a click or Enter. A link or button inside the row keeps its own click. */
  onRowClick?: (row: TData) => void;
  rowClassName?: (row: TData) => string | undefined;
  /** Replaces the default row height. */
  compact?: boolean;
};

function isInteractive(target: EventTarget): boolean {
  return target instanceof Element && target.closest("a, button, input, select, textarea") !== null;
}

const skeletonRows = 3;

export function DataTable<TData extends RowData>({
  columns,
  data,
  loading = false,
  emptyMessage,
  onRowClick,
  rowClassName,
  compact = false,
}: DataTableProps<TData>) {
  const table = useTable({ features: dataTableFeatures, columns, data });
  const rows = table.getRowModel().rows;
  const columnCount = table.getAllLeafColumns().length;

  // Cells keep the stock px-2; the -mx-2 wrapper keeps the first column aligned with the page content.
  return (
    <div className="-mx-2">
      <Table>
        <TableHeader>
          {table.getHeaderGroups().map((group) => (
            <TableRow key={group.id}>
              {group.headers.map((header) => (
                <TableHead key={header.id} className="text-sm font-medium text-foreground">
                  {header.isPlaceholder ? null : <table.FlexRender header={header} />}
                </TableHead>
              ))}
            </TableRow>
          ))}
        </TableHeader>
        <TableBody>
          {loading &&
            Array.from({ length: skeletonRows }, (_, rowIndex) => (
              <TableRow key={rowIndex} className="h-12">
                {Array.from({ length: columnCount }, (_, cellIndex) => (
                  <TableCell key={cellIndex}>
                    <Skeleton className="h-4 w-full max-w-40" />
                  </TableCell>
                ))}
              </TableRow>
            ))}
          {!loading && rows.length === 0 && (
            <TableRow>
              <TableCell
                colSpan={columnCount}
                className="h-24 whitespace-normal text-muted-foreground"
              >
                {emptyMessage}
              </TableCell>
            </TableRow>
          )}
          {!loading &&
            rows.map((row) => (
              <TableRow
                key={row.id}
                className={cn(
                  compact ? "h-10" : "h-12",
                  onRowClick &&
                    "cursor-pointer focus-visible:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:outline-none focus-visible:ring-inset",
                  rowClassName?.(row.original),
                )}
                tabIndex={onRowClick ? 0 : undefined}
                onClick={
                  onRowClick
                    ? (event: MouseEvent) => {
                        if (!isInteractive(event.target)) {
                          onRowClick(row.original);
                        }
                      }
                    : undefined
                }
                onKeyDown={
                  onRowClick
                    ? (event: KeyboardEvent) => {
                        if (event.key === "Enter" && event.target === event.currentTarget) {
                          onRowClick(row.original);
                        }
                      }
                    : undefined
                }
              >
                {row.getAllCells().map((cell) => (
                  <TableCell key={cell.id}>
                    <table.FlexRender cell={cell} />
                  </TableCell>
                ))}
              </TableRow>
            ))}
        </TableBody>
      </Table>
    </div>
  );
}
