import { useMemo, useState } from "react";
import {
  Alert,
  Box,
  Button,
  IconButton,
  Stack,
  Tooltip,
  Typography,
} from "@mui/material";
import AddIcon from "@mui/icons-material/Add";
import DeleteIcon from "@mui/icons-material/Delete";
import EditIcon from "@mui/icons-material/Edit";
import VerifiedUserIcon from "@mui/icons-material/VerifiedUser";
import { DataGrid, GridColDef, GridRenderCellParams } from "@mui/x-data-grid";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AllowEntry, apiErrorMessage, deleteAllow, listAllowlist } from "../api";
import { fmtDate, reasonNote } from "../format";
import AllowDialog from "../components/AllowDialog";
import ConfirmDialog from "../components/ConfirmDialog";

export default function AllowlistPage() {
  const qc = useQueryClient();
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<AllowEntry | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null);

  const allowlist = useQuery({
    queryKey: ["allowlist"],
    queryFn: listAllowlist,
    refetchInterval: 5_000,
  });

  const remove = useMutation({
    mutationFn: (value: string) => deleteAllow(value),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["allowlist"] });
      setDeleteTarget(null);
    },
  });

  const openAdd = () => {
    setEditing(null);
    setDialogOpen(true);
  };
  const openEdit = (entry: AllowEntry) => {
    setEditing(entry);
    setDialogOpen(true);
  };

  const columns = useMemo<GridColDef<AllowEntry>[]>(
    () => [
      { field: "value", headerName: "IP address", flex: 1, minWidth: 170, cellClassName: "mono" },
      {
        field: "reason",
        headerName: "Note",
        flex: 1,
        minWidth: 160,
        sortable: false,
        valueGetter: (_: unknown, row: AllowEntry) => reasonNote(row.reason),
      },
      {
        field: "created_at",
        headerName: "Added",
        width: 180,
        valueGetter: (_: unknown, row: AllowEntry) => fmtDate(row.created_at),
      },
      {
        field: "actions",
        headerName: "Actions",
        sortable: false,
        filterable: false,
        width: 110,
        renderCell: (p: GridRenderCellParams<AllowEntry>) => (
          <Stack direction="row">
            <Tooltip title="Edit note">
              <IconButton size="small" onClick={() => openEdit(p.row)}>
                <EditIcon fontSize="small" />
              </IconButton>
            </Tooltip>
            <Tooltip title="Remove from whitelist">
              <IconButton size="small" color="error" onClick={() => setDeleteTarget(p.row.value)}>
                <DeleteIcon fontSize="small" />
              </IconButton>
            </Tooltip>
          </Stack>
        ),
      },
    ],
    []
  );

  return (
    <Box>
      <Stack direction="row" alignItems="center" justifyContent="space-between" sx={{ mb: 3 }}>
        <Stack direction="row" alignItems="center" spacing={1}>
          <VerifiedUserIcon color="primary" />
          <Typography variant="h4">Whitelist</Typography>
        </Stack>
        <Button variant="contained" startIcon={<AddIcon />} onClick={openAdd}>
          Add entry
        </Button>
      </Stack>

      <Alert severity="info" sx={{ mb: 2 }}>
        Whitelisted IPs are never blocked — the whitelist takes precedence over all blocks at the edge, including
        feed-managed CIDR ranges. Use it to exempt a customer caught inside a blocked range.
      </Alert>

      {allowlist.isError && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {apiErrorMessage(allowlist.error)}
        </Alert>
      )}
      {remove.isError && (
        <Alert severity="error" sx={{ mb: 2 }} onClose={() => remove.reset()}>
          {apiErrorMessage(remove.error)}
        </Alert>
      )}

      <Box sx={{ height: 560, bgcolor: "background.paper", borderRadius: 2 }}>
        <DataGrid
          rows={allowlist.data ?? []}
          columns={columns}
          getRowId={(r) => r.value}
          loading={allowlist.isLoading}
          disableRowSelectionOnClick
        />
      </Box>

      <AllowDialog open={dialogOpen} onClose={() => setDialogOpen(false)} editing={editing} />
      <ConfirmDialog
        open={deleteTarget !== null}
        title={`Remove ${deleteTarget ?? ""} from whitelist?`}
        text="The entry loses its protection — matching blocks (if any) will be enforced again."
        confirmLabel="Remove"
        pending={remove.isPending}
        onConfirm={() => deleteTarget && remove.mutate(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
      />
    </Box>
  );
}
