package main

import (
	"strings"
	"testing"
)

func TestSpaceWorkerPrerequisites(t *testing.T) {
	t.Setenv("DEPLOYMENT_EDITION", "ENTERPRISE")
	const private = "worker-private"
	for _, key := range []string{"KNOWLEDGE_FS_BACKGROUND_DATABASE_URL", "DIFY_INNER_API_KEY", "DIFY_INNER_API_URL", "BILLING_API_URL", "BILLING_API_SECRET_KEY"} {
		t.Setenv(key, private)
	}
	for _, edition := range []string{"ENTERPRISE", "CLOUD"} {
		t.Setenv("DEPLOYMENT_EDITION", edition)
		if err := checkSpaceEnvironment(); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"KNOWLEDGE_FS_BACKGROUND_DATABASE_URL", "DIFY_INNER_API_KEY", "DIFY_INNER_API_URL", "BILLING_API_URL", "BILLING_API_SECRET_KEY"} {
		t.Setenv(key, " ")
		if err := checkSpaceEnvironment(); err == nil || strings.Contains(err.Error(), private) {
			t.Fatal(key, err)
		}
		t.Setenv(key, private)
	}
	t.Setenv("DEPLOYMENT_EDITION", "COMMUNITY")
	if checkSpaceEnvironment() == nil {
		t.Fatal("incompatible scheduling configuration accepted")
	}
}
