package httpapi

import "net/http"

func registerAPIRoutes(mux *http.ServeMux) {
	api := "/api/v1"
	mux.HandleFunc(api+"/projects", requireSubscribed(Projects))
	mux.HandleFunc(api+"/realtime", requireSubscribed(RealtimeEvents))
	mux.HandleFunc(api+"/push-tokens", requireAuth(PushTokens))
	// Creating a project with a cover is also a file upload, so it shares the
	// upload budget.
	mux.HandleFunc(api+"/projects/create-with-cover", requireSubscribed(withUserRateLimit("file_upload", fileUploadWindow, fileUploadLimit, CreateProjectWithCover)))
	mux.HandleFunc(api+"/projects/", requireSubscribed(Projects))
	mux.HandleFunc(api+"/project-members", requireSubscribed(ProjectMembers))
	mux.HandleFunc(api+"/project-members/", requireSubscribed(ProjectMember))
	mux.HandleFunc(api+"/project-invites", requireSubscribed(CreateProjectInvite))
	mux.HandleFunc(api+"/project-invites/accept", requireSubscribed(AcceptProjectInvite))
	// Sent invitations hold a place in the plan, so they have to be visible and
	// cancellable.
	mux.HandleFunc(api+"/project-invites/pending", requireSubscribed(PendingProjectInvites))
	mux.HandleFunc(api+"/project-invites/cancel", requireSubscribed(CancelProjectInvite))
	// The invitee may have no plan of their own: joining a paid project is allowed.
	mux.HandleFunc(api+"/project-invites/incoming", requireAuth(IncomingProjectInvites))
	mux.HandleFunc(api+"/project-invites/incoming/accept", requireAuth(AcceptIncomingProjectInvite))
	mux.HandleFunc(api+"/project-invites/incoming/decline", requireAuth(DeclineIncomingProjectInvite))
	mux.HandleFunc(api+"/cost-items", requireSubscribed(withProjectMutationRBAC(CostItems, "", nil)))
	mux.HandleFunc(api+"/cost-items/", requireSubscribed(withProjectMutationRBAC(CostItems, api+"/cost-items/", costItemProjectID)))
	mux.HandleFunc(api+"/expense-ai/search", requireSubscribed(ExpenseAISearch))
	mux.HandleFunc(api+"/daily-reports", requireSubscribed(withProjectMutationRBAC(DailyReports, "", nil)))
	mux.HandleFunc(api+"/daily-reports/", requireSubscribed(withProjectMutationRBAC(DailyReports, api+"/daily-reports/", dailyReportProjectID)))
	mux.HandleFunc(api+"/files", requireSubscribed(withProjectMutationRBAC(Files, "", nil)))
	mux.HandleFunc(api+"/files/upload", requireSubscribed(withUserRateLimit("file_upload", fileUploadWindow, fileUploadLimit, UploadFile)))
	mux.HandleFunc(api+"/files/download", requireSubscribed(DownloadFile))
	mux.HandleFunc(api+"/files/", requireSubscribed(withProjectMutationRBAC(Files, api+"/files/", fileProjectID)))
	mux.HandleFunc(api+"/tasks", requireSubscribed(withProjectMutationRBAC(Tasks, "", nil)))
	mux.HandleFunc(api+"/tasks/", requireSubscribed(withProjectMutationRBAC(Tasks, api+"/tasks/", taskProjectID)))
	mux.HandleFunc(api+"/audit-logs", requireSubscribed(AuditLogs))
	// Support has to be reachable exactly when something is wrong, including
	// when the subscription has lapsed.
	mux.HandleFunc(api+"/support/channels", requireAuth(SupportChannels))
	mux.HandleFunc(api+"/support/tickets", requireAuth(withUserRateLimit("support_ticket", supportTicketWindow, supportTicketLimit, SupportTickets)))
	mux.HandleFunc(
		api+"/support/public-tickets",
		withPublicSupportRateLimit(PublicSupportTickets),
	)
	mux.HandleFunc(api+"/app/version", AppVersion)
	alerts := &loginAlerts{}
	mux.HandleFunc(api+"/auth/sms/request", alerts.watch("запрос кода", withSMSRequestRateLimit(RequestSMSCode)))
	mux.HandleFunc(api+"/auth/sms/verify", alerts.watch("проверка кода", withSMSVerifyRateLimit(VerifySMSCode)))
	mux.HandleFunc(api+"/account/deletion/verify", withSMSVerifyRateLimit(VerifyAccountDeletionSMSCode))
	mux.HandleFunc(api+"/auth/session", alerts.watch("создание сессии", requireAuth(CreateSession)))
	mux.HandleFunc(api+"/auth/session/refresh", alerts.watch("обновление сессии", RefreshSession))
	mux.HandleFunc(api+"/auth/session/logout", LogoutSession)
	mux.HandleFunc(api+"/account", requireAccountDeletionAuth(DeleteAccount))
	mux.HandleFunc(api+"/subscriptions/plans", optionalAuth(ListPlans))
	mux.HandleFunc(api+"/subscriptions/status", requireAuth(SubscriptionStatus))
	mux.HandleFunc(api+"/subscriptions/checkout", requireAuth(SubscriptionCheckout))
	mux.HandleFunc(api+"/subscriptions/checkout/cancel", requireAuth(CancelSubscriptionCheckout))
	mux.HandleFunc(api+"/payments/obank/result", OBankResult)
}
