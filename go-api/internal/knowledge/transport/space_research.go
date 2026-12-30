package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"net/http"
)

func (a API) registerResearch(mux *http.ServeMux) {
	const tasks = "/research-tasks"
	const task = tasks + "/{task_id}"
	for _, r := range []struct {
		method, path string
		action       productAction
	}{
		{"GET", tasks, a.productRead("listResearchTasks", "", "CursorQuery", "ResearchTaskListResponse")},
		{"GET", task, a.productRead("getResearchTask", "task_id", "", "ResearchTaskResponse")},
		{"GET", task + "/partials", a.productRead("listResearchTaskPartials", "task_id", "ResearchTaskPartialsQuery", "ResearchTaskPartialListResponse")},
		{"POST", tasks, a.productWrite("", 202, usecase.ProductWrite{Operation: "createResearchTask", Input: "ResearchTaskCreatePayload", Reply: "ResearchTaskResponse"})},
		{"POST", tasks + "/plan", a.productWrite("", 200, usecase.ProductWrite{Operation: "planResearchTask", Input: "ResearchTaskPlanPayload", Reply: "ResearchTaskPlanResponse"})},
		{"DELETE", task, a.productWrite("task_id", 200, usecase.ProductWrite{Operation: "cancelResearchTask", Reply: "ResearchTaskResponse"})},
	} {
		mux.HandleFunc(r.method+" "+productSpace+r.path, a.consoleProduct(r.action, r.method != "GET"))
		mux.HandleFunc(r.method+" "+serviceSpace+r.path, a.serviceProduct(r.action))
	}
	mux.HandleFunc("POST "+serviceSpace+task+"/resume", a.serviceProduct(a.productWrite("task_id", 200, usecase.ProductWrite{Operation: "resumeResearchTask", Reply: "ResearchTaskResponse"})))
}
