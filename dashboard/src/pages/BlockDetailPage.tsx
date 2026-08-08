import { useMemo, useState } from "react";
import { useNavigate, useParams } from "react-router";
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  Chip,
  Stack,
  Typography,
} from "@mui/material";
import ArrowBackIcon from "@mui/icons-material/ArrowBack";
import BlockIcon from "@mui/icons-material/Block";
import LockOpenIcon from "@mui/icons-material/LockOpen";
import { DataGrid, GridColDef, GridRenderCellParams } from "@mui/x-data-grid";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import axios from "axios";
import { apiErrorMessage, BlockEntry, deleteBlock, getBlock, getBlockHistory } from "../api";
import { fmtDate, reasonNote } from "../format";
import BlockDialog from "../components/BlockDialog";
import ConfirmDialog from "../components/ConfirmDialog";

type HistoryRow = BlockEntry & { id: number };

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <Box>
      <Typography variant="overline" color="text.secondary">
        {label}
      </Typography>
      <Typography variant="body1">{children}</Typography>
    </Box>
  );
}

export default function BlockDetailPage() {
  const params = useParams();
  const value = decodeURIComponent(params.value ?? "");
  const navigate = useNavigate();
  const qc = useQueryClient();
  const [reblockOpen, setReblockOpen] = useState(false);
  const [unblockOpen, setUnblockOpen] = useState(false);

  const current = useQuery({
    queryKey: ["block", value],
    queryFn: () => getBlock(value),
    refetchInterval: 5_000,
    retry: (count, err) => !(axios.isAxiosError(err) && err.response?.status === 404) && count < 2,
  });
  const history = useQuery({
    queryKey: ["block-history", value],
    queryFn: () => getBlockHistory(value),
    refetchInterval: 5_000,
  });

  const unblock = useMutation({
    mutationFn: () => deleteBlock(value, "unblocked from dashboard"),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["block", value] });
      qc.invalidateQueries({ queryKey: ["block-history", value] });
      qc.invalidateQueries({ queryKey: ["blocks"] });
      setUnblockOpen(false);
    },
  });

  const notFound = axios.isAxiosError(current.error) && current.error.response?.status === 404;

  // History arrives oldest-first; show the latest change on top.
  const rows = useMemo<HistoryRow[]>(
    () => (history.data ?? []).map((e, i) => ({ ...e, id: i })).reverse(),
    [history.data]
  );

  const columns: GridColDef<HistoryRow>[] = [
    {
      field: "created_at",
      headerName: "Changed at",
      width: 180,
      valueGetter: (_: unknown, row: HistoryRow) => fmtDate(row.created_at),
    },
    {
      field: "action",
      headerName: "Change",
      width: 120,
      renderCell: (p: GridRenderCellParams<HistoryRow>) =>
        p.row.action === "unblocked" ? (
          <Chip size="small" label="unblocked" color="success" variant="outlined" />
        ) : (
          <Chip size="small" label="blocked" color="error" />
        ),
    },
    {
      field: "source",
      headerName: "Source",
      width: 140,
      renderCell: (p: GridRenderCellParams<HistoryRow>) => (
        <Chip size="small" variant="outlined" label={p.row.source} />
      ),
    },
    {
      field: "block_from",
      headerName: "From",
      width: 180,
      valueGetter: (_: unknown, row: HistoryRow) => fmtDate(row.block_from),
    },
    {
      field: "block_to",
      headerName: "To",
      width: 180,
      valueGetter: (_: unknown, row: HistoryRow) => fmtDate(row.block_to),
    },
    {
      field: "reason",
      headerName: "Reason",
      flex: 1,
      minWidth: 160,
      sortable: false,
      valueGetter: (_: unknown, row: HistoryRow) => reasonNote(row.reason),
    },
  ];

  return (
    <Box>
      <Stack direction="row" alignItems="center" justifyContent="space-between" sx={{ mb: 3 }}>
        <Stack direction="row" alignItems="center" spacing={1}>
          <Button startIcon={<ArrowBackIcon />} onClick={() => navigate(-1)}>
            Back
          </Button>
          <Typography variant="h4" className="mono">
            {value}
          </Typography>
          {current.data &&
            (current.data.active ? (
              <Chip label="active" color="error" />
            ) : (
              <Chip label={current.data.action === "unblocked" ? "unblocked" : "expired"} variant="outlined" />
            ))}
        </Stack>
        <Stack direction="row" spacing={1}>
          {current.data?.active && (
            <Button
              variant="outlined"
              color="success"
              startIcon={<LockOpenIcon />}
              onClick={() => setUnblockOpen(true)}
            >
              Unblock
            </Button>
          )}
          <Button variant="contained" color="error" startIcon={<BlockIcon />} onClick={() => setReblockOpen(true)}>
            Block again
          </Button>
        </Stack>
      </Stack>

      {notFound && <Alert severity="info" sx={{ mb: 3 }}>No block record exists for this value.</Alert>}
      {current.isError && !notFound && (
        <Alert severity="error" sx={{ mb: 3 }}>
          {apiErrorMessage(current.error)}
        </Alert>
      )}
      {unblock.isError && (
        <Alert severity="error" sx={{ mb: 3 }} onClose={() => unblock.reset()}>
          {apiErrorMessage(unblock.error)}
        </Alert>
      )}

      {current.data && (
        <Card variant="outlined" sx={{ mb: 3 }}>
          <CardContent>
            <Stack direction={{ xs: "column", sm: "row" }} spacing={4} flexWrap="wrap" useFlexGap>
              <Field label="Action">{current.data.action}</Field>
              <Field label="Source">{current.data.source}</Field>
              <Field label="Window">
                {fmtDate(current.data.block_from)} → {fmtDate(current.data.block_to)}
              </Field>
              <Field label="Reason">{reasonNote(current.data.reason)}</Field>
            </Stack>
          </CardContent>
        </Card>
      )}

      <Typography variant="h6" sx={{ mb: 1 }}>
        Block history
      </Typography>
      {history.isError ? (
        <Alert severity="error">{apiErrorMessage(history.error)}</Alert>
      ) : (
        <Box sx={{ height: 480, bgcolor: "background.paper", borderRadius: 2 }}>
          <DataGrid
            rows={rows}
            columns={columns}
            loading={history.isLoading}
            disableRowSelectionOnClick
          />
        </Box>
      )}

      <BlockDialog open={reblockOpen} onClose={() => setReblockOpen(false)} initialValue={value} />
      <ConfirmDialog
        open={unblockOpen}
        title={`Unblock ${value}?`}
        text="Writes an unblock tombstone to the history and removes the entry from the edge blocklist."
        confirmLabel="Unblock"
        pending={unblock.isPending}
        onConfirm={() => unblock.mutate()}
        onClose={() => setUnblockOpen(false)}
      />
    </Box>
  );
}
