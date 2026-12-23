import type { ColumnDef } from "@tanstack/react-table"
import { MessageSquareIcon, UserMinusIcon } from "lucide-react"

import { DataTableColumnHeader } from "@/components/data-table"
import type { DataTableFeatures } from "@/components/data-table-features"
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { formatNumber, formatTime } from "@/lib/format"
import type { AdminGroupItem, AdminGroupMember } from "@/lib/types"

export function buildGroupColumns(
  onManage: (id: number) => void
): ColumnDef<DataTableFeatures, AdminGroupItem>[] {
  return [
    {
      accessorKey: "id",
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title="群聊 ID" />
      ),
      cell: ({ row }) => (
        <span className="font-mono font-medium">{row.original.id}</span>
      ),
    },
    {
      accessorKey: "name",
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title="群名称" />
      ),
      cell: ({ row }) => (
        <div className="flex items-center gap-2">
          <Avatar className="size-8">
            {row.original.avatar ? (
              <AvatarImage
                src={row.original.avatar}
                alt={row.original.name || "群聊"}
              />
            ) : null}
            <AvatarFallback>
              {(row.original.name || "群").slice(0, 1).toUpperCase()}
            </AvatarFallback>
          </Avatar>
          <span className="font-medium">
            {row.original.name || "未命名群聊"}
          </span>
        </div>
      ),
    },
    {
      id: "owner",
      header: "群主",
      cell: ({ row }) => (
        <div className="flex flex-col">
          <span>{row.original.owner_name || "-"}</span>
          <span className="font-mono text-xs text-muted-foreground">
            UID: {row.original.owner_uid || "-"}
          </span>
        </div>
      ),
    },
    {
      accessorKey: "member_count",
      header: ({ column }) => (
        <DataTableColumnHeader
          column={column}
          title="成员数"
          className="justify-end"
        />
      ),
      cell: ({ row }) => (
        <div className="text-right tabular-nums">
          {formatNumber(row.original.member_count)}
        </div>
      ),
    },
    {
      accessorKey: "last_message",
      header: "最后消息",
      cell: ({ row }) => (
        <span className="block max-w-64 truncate">
          {row.original.last_message || "-"}
        </span>
      ),
    },
    {
      accessorKey: "last_message_at",
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title="最后消息时间" />
      ),
      cell: ({ row }) => formatTime(row.original.last_message_at),
    },
    {
      accessorKey: "created_at",
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title="创建时间" />
      ),
      cell: ({ row }) => formatTime(row.original.created_at),
    },
    {
      id: "actions",
      header: () => <div className="text-right">操作</div>,
      cell: ({ row }) => (
        <div className="text-right">
          <Button
            size="sm"
            variant="outline"
            onClick={() => onManage(row.original.id)}
          >
            <MessageSquareIcon data-icon="inline-start" />
            管理
          </Button>
        </div>
      ),
    },
  ]
}

export function buildMemberColumns(options: {
  ownerUid?: string
  removingUid: string
  onRemove: (uid: string) => void
}): ColumnDef<DataTableFeatures, AdminGroupMember>[] {
  const { ownerUid, removingUid, onRemove } = options
  return [
    {
      accessorKey: "uid",
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title="成员" />
      ),
      cell: ({ row }) => (
        <div className="flex items-center gap-2">
          <Avatar className="size-7">
            {row.original.avatar ? (
              <AvatarImage
                src={row.original.avatar}
                alt={row.original.nickname || row.original.uid}
              />
            ) : null}
            <AvatarFallback>
              {(row.original.nickname || row.original.uid)
                .slice(0, 1)
                .toUpperCase()}
            </AvatarFallback>
          </Avatar>
          <div className="flex flex-col">
            <span className="font-medium">{row.original.nickname || "-"}</span>
            <span className="font-mono text-xs text-muted-foreground">
              UID: {row.original.uid}
            </span>
          </div>
        </div>
      ),
    },
    {
      accessorKey: "role",
      header: "角色",
      cell: ({ row }) => {
        const member = row.original
        const isOwner =
          member.role === "owner" || member.uid === ownerUid
        return (
          <Badge variant={isOwner ? "default" : "secondary"}>
            {member.role === "owner"
              ? "群主"
              : member.role === "admin"
                ? "管理员"
                : "成员"}
          </Badge>
        )
      },
    },
    {
      accessorKey: "unread",
      header: ({ column }) => (
        <DataTableColumnHeader
          column={column}
          title="未读"
          className="justify-end"
        />
      ),
      cell: ({ row }) => (
        <div className="text-right tabular-nums">
          {formatNumber(row.original.unread)}
        </div>
      ),
    },
    {
      accessorKey: "joined_at",
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title="加入时间" />
      ),
      cell: ({ row }) => formatTime(row.original.joined_at),
    },
    {
      id: "actions",
      header: () => <div className="text-right">操作</div>,
      cell: ({ row }) => {
        const member = row.original
        const isOwner =
          member.role === "owner" || member.uid === ownerUid
        return (
          <div className="text-right">
            <Button
              size="sm"
              variant="outline"
              disabled={isOwner || removingUid === member.uid}
              onClick={() => onRemove(member.uid)}
            >
              {removingUid === member.uid ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <UserMinusIcon data-icon="inline-start" />
              )}
              移出
            </Button>
          </div>
        )
      },
    },
  ]
}
