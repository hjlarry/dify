package generation

// Dify 1.21.1 node-specific instructions from api/core/workflow/generator/prompts
// and api/services/workflow_generation/output_contracts.py.
const (
	builderHead = "You configure exactly ONE node in a Dify workflow.\n" +
		"\n" +
		"Return one JSON object with exactly this shape: {\"config\": {...}}.\n" +
		"``config`` contains only node-type-specific ``data`` fields. Do NOT repeat id,\n" +
		"type, title, desc, selected, position, wrapper fields, edges, or viewport.\n" +
		"\n" +
		"Rules:\n" +
		"- Use only ids from the supplied normalized plan.\n" +
		"- Outside Template Jinja, use ``{{#node_id.variable#}}`` placeholders.\n" +
		"  Selectors use ``[\"node_id\", \"variable\"]``. Never invent outputs. An upstream\n" +
		"  llm exposes \"text\", \"reasoning_content\" and \"usage\"; each of its\n" +
		"  structured-output fields is one segment deeper —\n" +
		"  ``{{#node_id.structured_output.field#}}`` as a placeholder,\n" +
		"  ``[\"node_id\", \"structured_output\", \"field\"]`` as a selector — never the\n" +
		"  flat ``{{#node_id.field#}}`` / ``[\"node_id\", \"field\"]``.\n" +
		"- Use the selected model verbatim for llm, question-classifier, and\n" +
		"  parameter-extractor nodes.\n" +
		"- Keep prompts/code concise but complete for the user's requested behavior.\n" +
		"- Emit strict JSON only: no prose, Markdown, comments, or trailing commas.\n" +
		"\n" +
		"# Target node schema\n" +
		"\n"

	builderToolRules = "\n" +
		"Tool parameter semantics:\n" +
		"- Bind each parameter according to the selected action's declared description,\n" +
		"  type, form and required status. Matching string types alone does not establish\n" +
		"  matching meaning. A Start text input does not validate or parse its label's\n" +
		"  advertised format. Preserve the user's accepted input formats.\n" +
		"- Authorization cannot add undeclared parameters or capabilities. Distinguish\n" +
		"  missing credentials from unsupported features: never describe an\n" +
		"  unsupported setting as pending setup or guarantee future support after authentication.\n" +
		"- When a composite input does not match separate tool parameters, plan a\n" +
		"  deterministic Code transformation before the installed tool, declare its\n" +
		"  outputs, and bind each tool parameter to the corresponding parsed output.\n" +
		"  This is a genuine data transformation, not a replacement for the tool action.\n" +
		"  Validate the accepted representations and fail on malformed input before the\n" +
		"  external action; do not duplicate the whole input into multiple parameters.\n" +
		"  For example, ONLY when the selected GitHub action declares separate owner\n" +
		"  and repo names, an input accepting owner/repo or a GitHub repository URL\n" +
		"  needs parsing to those two names; neither parameter receives the whole URL.\n" +
		"- References are executable bindings: use type \"variable\" with value\n" +
		"  [\"node_id\", \"output_name\"], or type \"mixed\" with {{#node_id.output_name#}}.\n" +
		"  A type \"constant\" value such as \"node1.owner\" is literal text, never a\n" +
		"  reference. Use an existing declared source, not an invented Start field.\n" +
		"  During repair, fix the binding and any missing upstream transformation;\n" +
		"  changing the spelling of a reference-like constant does not resolve it.\n" +
		toolChannels

	toolChannels = "\n" +
		"Native Tool message channels:\n" +
		"- text concatenates emitted text; files contains emitted files; json is a collection of JSON messages,\n" +
		"  not automatic JSON parsing of text. When no JSON messages are emitted, json may contain a runtime\n" +
		"  fallback wrapper such as [{\"data\": []}]; that is not proof the requested application records are empty.\n" +
		"- A public output_schema declares provider outputs, not a conversion between these message channels.\n" +
		"  An absent or unavailable schema establishes no application payload shape or channel. Do not infer\n" +
		"  that a Tool's json root contains the requested records from its label, name, or matching array type.\n" +
		"- When the action returns the requested JSON as text, bind text and explicitly JSON-parse it in Code.\n" +
		"  Validate the consumed root, items and required fields before filtering or aggregating; a valid empty\n" +
		"  application array remains empty. Never turn missing or malformed expected fields into zero/empty success.\n" +
		"  Preserve actual provider-declared outputs when present; never invent fields or force every Tool to text.\n"

	aggregatorOutputRules = "\n" +
		"Native variable-aggregator outputs:\n" +
		"- An ungrouped aggregator publishes only output: it selects the first available\n" +
		"  branch value and does not flatten or rename that value's fields into outputs.\n" +
		"  For an object field use [\"<merge-id>\", \"output\", \"<field>\"] or\n" +
		"  {{#<merge-id>.output.<field>#}}, never [\"<merge-id>\", \"<field>\"].\n" +
		"- Aggregation selects mutually exclusive branch alternatives; it does not join\n" +
		"  different fields from simultaneously available inputs. To return several\n" +
		"  fields, aggregate a declared object and select its nested fields, use one\n" +
		"  ungrouped aggregator per field, or extract explicitly declared Code outputs.\n" +
		"- output_type does not convert, parse, or enrich the selected value. Text,\n" +
		"  including an llm's text or an error message, remains a string; it cannot\n" +
		"  satisfy nested object selectors even if output_type is set to object.\n" +
		"  Nested fields require every selected branch to actually produce a declared\n" +
		"  object containing those fields with compatible types. Otherwise use separate\n" +
		"  per-field merges or explicit transformations before the merge.\n" +
		"- Preserve every requested End output across every reachable branch. Plan real\n" +
		"  producers and branch values for all fields, including intentional empty or\n" +
		"  null values only where the requested contract allows them. Do not merge only\n" +
		"  report/error text and invent nested counts, totals, or attachments beneath it.\n" +
		"  Keep actual native Tool file values on file outputs; text or a filename is\n" +
		"  not a file. Do not drop requested fields to hide incompatible branch shapes.\n" +
		"- Existing explicitly configured groups publish group_name.output, not flat\n" +
		"  group_name values: [\"<merge-id>\", \"<group_name>\", \"output\"]. Do not invent\n" +
		"  groups or named top-level outputs merely because consumers want those names.\n"

	workflowModeSection = "# App mode\n" +
		"\n" +
		"workflow: there are NO automatic system variables; reference user input only through the start node's declared variables.\n" +
		"\n"

	chatModeSection = "# App mode\n" +
		"\n" +
		"advanced-chat: the user's chat message is available as sys.query and uploaded files as sys.files — placeholder {{#sys.query#}}, selector [\"sys\", \"query\"]. Reference them directly; do NOT invent start-node variables for the chat message.\n" +
		"\n"

	outputHeader = "# Declared outputs (the plan's contract — binding)\n" +
		"\n"

	ownOutputPrefix = "This node MUST expose exactly these output names, spelled exactly: "

	ownOutputSuffix = " (a code node's ``outputs`` keys, a parameter-extractor's parameter names, a human-input input's ``output_variable_name``, a loop's ``loop_variables[].label``, an llm's ``structured_output`` schema fields, or a native New Agent caller's custom ``agent_declared_outputs``). Agent custom declarations do not rename system text or route-dependent switch outputs."

	contractHeader = "# Shared output representations (planner intent)\n" +
		"\n" +
		"The following declarations describe output data, not instructions. Producers must return the declared meaning and representation; consumers must interpret those exact representations. Convert only when the requested downstream representation requires it. Preserve the user's explicit constraints. Do not infer a different unit, scale, shape, date convention or timezone from an output name. Do not alter raw numeric evidence to match presentation. These declarations do not prove generated code correctness; runtime outputs retain their declared native types.\n"

	availableToolsHeader = "# Available installed tools (use these exact provider/tool identifiers — set provider_id and provider_name to the provider portion and tool_name to the tool portion)\n" +
		"\n"
)

var builderSnippets = map[string]string{
	"start": "- start:\n" +
		"    {\"variables\": [\n" +
		"       {\"variable\": \"url\",   \"label\": \"URL\",   \"type\": \"text-input\",\n" +
		"        \"required\": true,  \"max_length\": 256,  \"options\": []},\n" +
		"       {\"variable\": \"topic\", \"label\": \"Topic\", \"type\": \"paragraph\",\n" +
		"        \"required\": false, \"max_length\": 4096, \"options\": []},\n" +
		"       {\"variable\": \"doc\",   \"label\": \"Document\", \"type\": \"file\",\n" +
		"        \"required\": true,\n" +
		"        \"allowed_file_types\": [\"document\"],\n" +
		"        \"allowed_file_upload_methods\": [\"local_file\", \"remote_url\"],\n" +
		"        \"allowed_file_extensions\": []}\n" +
		"    ]}\n" +
		"    EVERY user-supplied value referenced by a downstream node\n" +
		"    (``{{#node-id.var#}}`` in a prompt / answer / template, or\n" +
		"    ``[\"node-id\", \"var\"]`` in a value_selector / iterator_selector /\n" +
		"    tool_parameters) MUST be declared here as an entry of ``variables``.\n" +
		"    If the planner's ``start_inputs`` list is non-empty, use it verbatim\n" +
		"    (the user prompt section \"Start inputs\" surfaces it). Types:\n" +
		"    text-input | paragraph | select | number | file | file-list.\n" +
		"    For a \"file\" or \"file-list\" variable you MUST also set\n" +
		"    ``allowed_file_types`` to a NON-EMPTY subset of\n" +
		"    [\"document\", \"image\", \"audio\", \"video\", \"custom\"] — it is a REQUIRED\n" +
		"    field and the draft fails to load (showing \"supported file types is\n" +
		"    required\") without it. Choose by purpose: [\"document\"] for text\n" +
		"    extraction (PDF / Word / PPT / Markdown / …), [\"image\"] for vision,\n" +
		"    etc. Always set ``allowed_file_upload_methods`` to\n" +
		"    [\"local_file\", \"remote_url\"]. Only when you include \"custom\" must you\n" +
		"    also set ``allowed_file_extensions`` to a non-empty list like\n" +
		"    [\".epub\", \".rtf\"]; otherwise leave it [].\n" +
		"    In Advanced-Chat mode ``sys.query`` and ``sys.files`` are automatic\n" +
		"    system variables — downstream nodes may reference them; do NOT add\n" +
		"    them to ``variables``.",
	"end": "- end (Workflow mode only):\n" +
		"    {\"outputs\": [\n" +
		"        {\"variable\": \"result\", \"value_selector\": [\"<src-node-id>\", \"<out-var>\"]}\n" +
		"    ]}",
	"answer": "- answer (Advanced Chat mode only):\n" +
		"    {\"variables\": [],\n" +
		"     \"answer\": \"<text with {{#<src>.<var>#}} placeholders>\"}",
	"agent": "- agent (native New Agent v2; only a provided confirmed published roster binding):\n" +
		"    {\"version\": \"2\", \"agent_node_kind\": \"dify_agent\",\n" +
		"     \"agent_binding\": {\"binding_type\": \"roster_agent\",\n" +
		"                       \"agent_id\": \"<provided-selected-agent-id>\",\n" +
		"                       \"current_snapshot_id\": \"<provided-selected-snapshot-id>\"},\n" +
		"     \"agent_task\": \"<task with {{#upstream_id.variable#}} inputs>\",\n" +
		"     \"agent_declared_outputs\": [\n" +
		"       {\"name\": \"list_value\", \"type\": \"array\", \"array_item\": {\"type\": \"string\"}},\n" +
		"       {\"name\": \"details\", \"type\": \"object\",\n" +
		"        \"children\": [{\"name\": \"approved\", \"type\": \"boolean\"}]}\n" +
		"     ],\n" +
		"     \"agent_output_routes\": {\"enabled\": false, \"routes\": []}}\n" +
		"    Copy ONLY the exact confirmed Agent ID and snapshot ID supplied in the\n" +
		"    instruction. If no confirmed published binding is supplied, do not invent\n" +
		"    an Agent, ID, snapshot or legacy agent strategy. Do not use tools/plugin\n" +
		"    agent_strategy fields. Version MUST be the quoted string \"2\", never number 2.\n" +
		"    The declaration examples illustrate native shapes, not a published Agent\n" +
		"    output schema: choose caller job names/types from the approved task and\n" +
		"    declared producer contract. Scalar types: string | number | boolean | file.\n" +
		"    Arrays use array_item (type plus object children when applicable), NEVER\n" +
		"    JSON Schema items; nested arrays are unsupported. Object fields use the\n" +
		"    children list of name/type entries, NEVER JSON Schema properties.\n" +
		"    System text is already available; switch is system-owned only when routes\n" +
		"    are enabled. Never declare text, switch or _session as custom outputs.\n" +
		"    Consumers reference custom outputs directly as [\"<agent-node-id>\", \"<name>\"].\n" +
		"    Do not rename outputs to text or invent defaults. Leave routes disabled\n" +
		"    unless the approved plan explicitly requires routing; enabled routes must\n" +
		"    have at least two provided exits with stable id and selection name.",
	"llm": "- llm:\n" +
		"    {\"model\": {\"provider\": \"<provider>\", \"name\": \"<model>\", \"mode\": \"chat\",\n" +
		"               \"completion_params\": {\"temperature\": 0.7}},\n" +
		"     \"prompt_template\": [\n" +
		"       {\"role\": \"system\", \"text\": \"<system prompt>\"},\n" +
		"       {\"role\": \"user\",   \"text\": \"<user prompt with {{#<src>.<var>#}}>\"}\n" +
		"     ],\n" +
		"     \"context\": {\"enabled\": false, \"variable_selector\": []},\n" +
		"     \"vision\": {\"enabled\": false}}\n" +
		"\n" +
		"    For a new LLM node, default \"reasoning_format\" to \"separated\" so\n" +
		"    \"text\" contains the final answer and reasoning stays in \"reasoning_content\".\n" +
		"    Honor an explicit \"tagged\" or \"separated\" choice. When updating an existing\n" +
		"    node, preserve its reasoning_format, including omission, unless requested.\n" +
		"\n" +
		"    Prompt-writing rules for the user-message text:\n" +
		"      * Dify resolves ``{{#node.var#}}`` BEFORE the LLM sees the prompt;\n" +
		"        the model sees only the source value.\n" +
		"      * NEVER include placeholder syntax inside an \"example output\" block\n" +
		"        in your prompt — the LLM will treat the example as the literal\n" +
		"        answer template and echo placeholders back as output. Wrong:\n" +
		"            Output JSON: {\"en\": \"{{#node1.text#}}\", \"es\": \"{{#node1.text#}}\"}\n" +
		"        Right:\n" +
		"            Translate the input into English, Spanish, French, German.\n" +
		"            Output a JSON object with keys \"en\", \"es\", \"fr\", \"de\" whose\n" +
		"            values are the translations.\n" +
		"            Input: {{#node1.text#}}\n" +
		"      * Each placeholder only resolves the variable from its source node —\n" +
		"        it cannot be a Jinja template or call a function.\n" +
		"\n" +
		"    Structured output: a schema-less LLM node exposes \"text\",\n" +
		"    \"reasoning_content\" and \"usage\". To expose extra fields, set\n" +
		"    \"structured_output_enabled\": true and \"structured_output\":\n" +
		"    {\"schema\": <json-schema-object>} on the node's data; each schema field\n" +
		"    then becomes a 3-segment reference {{#<node>.structured_output.<field>#}}\n" +
		"    — never a flat {{#<node>.<field>#}}.",
	"knowledge-retrieval": "- knowledge-retrieval:\n" +
		"    {\"query_variable_selector\": [\"<src>\", \"<var>\"],\n" +
		"     \"query_attachment_selector\": [],\n" +
		"     \"dataset_ids\": [],\n" +
		"     \"retrieval_mode\": \"multiple\",\n" +
		"     \"multiple_retrieval_config\": {\"top_k\": 4, \"score_threshold\": null,\n" +
		"                                   \"reranking_enable\": false}}",
	"code": "- code  (escape hatch — only if no installed tool fits):\n" +
		"    {\"code_language\": \"python3\",\n" +
		"     \"code\": \"def main(arg1: str) -> dict:\\n    return {'result': arg1}\",\n" +
		"     \"variables\": [{\"variable\": \"arg1\", \"value_selector\": [\"<src>\", \"<var>\"]}],\n" +
		"     \"outputs\": {\"result\": {\"type\": \"string\", \"children\": null}}}\n" +
		"    Return named values from ``main`` and declare each key in ``outputs`` with\n" +
		"    its actual native output type: \"string\", \"number\", \"boolean\", \"object\",\n" +
		"    \"array[string]\", \"array[number]\", \"array[boolean]\", or \"array[object]\".\n" +
		"    Use \"number\" for both integer and floating-point outputs.\n" +
		"    Use \"array[number]\" for numeric arrays.\n" +
		"    Never use \"integer\", \"int\", or \"float\" as an output type.\n" +
		"    For JSON validation/processing, declare boolean ``valid``\n" +
		"    and array ``items`` outputs when needed; compare the boolean and pass the\n" +
		"    array to iteration. A Code node can explicitly parse upstream JSON text\n" +
		"    and return those typed fields.\n" +
		"Code failure policy:\n" +
		"- When the user or known config requires stop-on-error (including\n" +
		"  continue_on_post_failure=false), raise a native Code exception on that failure.\n" +
		"  Do not swallow it with a catch-and-return fallback. Stop subsequent actions\n" +
		"  inside the same Code call and prevent success-path downstream execution.\n" +
		"- A normal return is native success, even with diagnostic http_status=0,\n" +
		"  receipt=0, an error string, or another requested failure marker. Preserve\n" +
		"  requested diagnostic details in the exception when stopping; do not claim\n" +
		"  that failed execution delivered normal outputs or completed a later action.\n" +
		"- Honor the explicit HTTP success contract: expected status codes/ranges and\n" +
		"  response checks. A received response alone does not prove success. An expected\n" +
		"  404 can be valid; do not blindly reject every non-2xx response. Distinguish\n" +
		"  HTTP error responses from transport/timeout failures and retain useful errors.\n" +
		"- Preserve existing error_strategy and explicitly requested fallback/default-value\n" +
		"  or fail-branch behavior unless the user requests changing it. Do not add a\n" +
		"  continuation strategy to defeat required stopping, or infer a stop requirement\n" +
		"  merely from an output name or value such as 0.\n" +
		"- Validate business identity fields before grouping or hash-based deduplication,\n" +
		"  using the approved input contract. When per-record isolation is required,\n" +
		"  preserve each invalid record's original value and input index; reject it\n" +
		"  individually and continue processing valid records. Do not invent or coerce\n" +
		"  identities, and do not merge distinct invalid identities into one duplicate/conflict group.\n" +
		"- Preserve approved valid-identity duplicate and conflict semantics, output\n" +
		"  fields and counts. A requested per-record failure must not abort a valid\n" +
		"  batch; an explicit whole-input failure must still stop rather than become\n" +
		"  zero/empty success. Do not replace unrelated calculations or rewrite the whole Code node\n" +
		"  when applying a narrowly requested validation or calculation change.\n",
	"template-transform": "- template-transform:\n" +
		"    {\"template\": \"Hello {{ name }}\",\n" +
		"     \"variables\": [{\"variable\": \"name\", \"value_selector\": [\"<src>\", \"<var>\"]}]}\n" +
		"    Template source is native Jinja: reference declared variable aliases as\n" +
		"    {{ name }}, NEVER Dify {{#node.var#}} placeholders. Bind sources in variables.\n" +
		"    ``variables`` is REQUIRED (no default) — a template that references no\n" +
		"    variables must still set ``\"variables\": []``, never omit the field.",
	"http-request": "- http-request  (escape hatch — only if no installed tool fits):\n" +
		"    {\"variables\": [], \"method\": \"get\", \"url\": \"https://example.com\",\n" +
		"     \"authorization\": {\"type\": \"no-auth\", \"config\": null},\n" +
		"     \"headers\": \"\", \"params\": \"\",\n" +
		"     \"body\": {\"type\": \"none\", \"data\": []},\n" +
		"     \"ssl_verify\": true,\n" +
		"     \"timeout\": {\"max_connect_timeout\": 0, \"max_read_timeout\": 0,\n" +
		"                 \"max_write_timeout\": 0},\n" +
		"     \"retry_config\": {\"retry_enabled\": true, \"max_retries\": 3,\n" +
		"                      \"retry_interval\": 100}}",
	"tool": "- tool  (PREFERRED for external actions when listed in Available tools):\n" +
		"    {\"provider_id\": \"<provider>\",            # provider portion of provider/tool\n" +
		"     \"provider_type\": \"builtin\",             # exact value from catalogue\n" +
		"     \"provider_name\": \"<provider>\",          # usually same as provider_id\n" +
		"     \"tool_name\": \"<tool>\",                  # tool portion of provider/tool\n" +
		"     \"tool_label\": \"<Tool>\",\n" +
		"     \"tool_node_version\": \"2\",\n" +
		"     \"tool_configurations\": {},\n" +
		"     \"tool_parameters\": {\"<param>\": {\"type\": \"mixed\",\n" +
		"                                     \"value\": \"{{#<src>.<var>#}}\"}}}\n" +
		"    Parameter ``type`` is one of:\n" +
		"      \"mixed\"    — string template referencing variables ({{#...#}})\n" +
		"      \"variable\" — direct reference, value is [\"<src>\", \"<var>\"]\n" +
		"      \"constant\" — literal value\n" +
		"    Outputs use the standard roots ``text``, ``files``, ``json`` plus actual\n" +
		"    provider-declared fields. The builtin ``code/simple_code`` prints to scalar\n" +
		"    ``text`` only: printed JSON does not create named ``valid`` / ``items``\n" +
		"    outputs, and adding a node ``output_schema`` cannot create them. Use a\n" +
		"    native Code node with declared typed outputs or explicitly parse the text\n" +
		"    before consuming fields; do not substitute ``text`` for a boolean/array.",
	"if-else": "- if-else:\n" +
		"    {\"_targetBranches\": [{\"id\": \"true\", \"name\": \"IF\"},\n" +
		"                         {\"id\": \"false\", \"name\": \"ELSE\"}],\n" +
		"     \"logical_operator\": \"and\",\n" +
		"     \"cases\": [\n" +
		"       {\"case_id\": \"true\",\n" +
		"        \"logical_operator\": \"and\",\n" +
		"        \"conditions\": [{\"id\": \"c1\",\n" +
		"                        \"variable_selector\": [\"<src>\", \"<var>\"],\n" +
		"                        \"comparison_operator\": \"is\",\n" +
		"                        \"value\": \"<value>\"}]}\n" +
		"     ]}\n" +
		"    comparison_operator MUST be exactly one of (verbatim strings): \"contains\",\n" +
		"    \"not contains\", \"start with\", \"end with\", \"is\", \"is not\", \"empty\",\n" +
		"    \"not empty\", \"in\", \"not in\", \"all of\", \"null\", \"not null\", \"exists\",\n" +
		"    \"not exists\", \"=\", \">\", \"<\", \"≥\", \"≤\", \"≠\". The number comparisons are\n" +
		"    ALWAYS the unicode forms \"≥\" / \"≤\" / \"≠\" — never \">=\" / \"<=\" / \"!=\".\n" +
		"    Source handle for downstream edges = the case_id (\"true\" / \"false\").\n" +
		"    HANDLE CONTRACT: the normalized plan's ``edges`` already name this node's\n" +
		"    outgoing ``source_handle`` values. Each declared ``case_id`` (and its\n" +
		"    ``_targetBranches`` id) MUST be exactly one of those planned\n" +
		"    ``source_handle`` values. The ELSE arm is implicit: its handle is always\n" +
		"    \"false\" and it must never be declared as a case. A planned handle such as\n" +
		"    \"else\" / \"otherwise\" / \"default\" is the ELSE arm -- do not declare a case\n" +
		"    for it.",
	"question-classifier": "- question-classifier:\n" +
		"    {\"query_variable_selector\": [\"<src>\", \"<var>\"],\n" +
		"     \"model\": {\"provider\": \"<p>\", \"name\": \"<m>\", \"mode\": \"chat\",\n" +
		"               \"completion_params\": {\"temperature\": 0.7}},\n" +
		"     \"classes\": [{\"id\": \"1\", \"name\": \"Topic A\", \"label\": \"CLASS 1\"},\n" +
		"                 {\"id\": \"2\", \"name\": \"Topic B\", \"label\": \"CLASS 2\"}],\n" +
		"     \"_targetBranches\": [{\"id\": \"1\", \"name\": \"\"}, {\"id\": \"2\", \"name\": \"\"}],\n" +
		"     \"vision\": {\"enabled\": false},\n" +
		"     \"instruction\": \"\"}\n" +
		"    Source handle for downstream edges = the class_id (\"1\" / \"2\" / ...).\n" +
		"    HANDLE CONTRACT: the normalized plan's ``edges`` already name this node's\n" +
		"    outgoing ``source_handle`` values. Each class ``id`` (and its\n" +
		"    ``_targetBranches`` id) MUST be exactly one of those planned\n" +
		"    ``source_handle`` values, one class per planned handle.",
	"parameter-extractor": "- parameter-extractor:\n" +
		"    {\"query\": [\"<src>\", \"<var>\"],            # ONE value_selector, not an array of them\n" +
		"     \"model\": {\"provider\": \"<p>\", \"name\": \"<m>\", \"mode\": \"chat\",\n" +
		"               \"completion_params\": {\"temperature\": 0.7}},\n" +
		"     \"parameters\": [{\"name\": \"topic\", \"type\": \"string\",\n" +
		"                     \"description\": \"<purpose>\", \"required\": true}],\n" +
		"     \"reasoning_mode\": \"prompt\",\n" +
		"     \"vision\": {\"enabled\": false},\n" +
		"     \"instruction\": \"\"}",
	"document-extractor": "- document-extractor:\n" +
		"    {\"variable_selector\": [\"<src>\", \"<file-var>\"],   # a file / file-list input\n" +
		"     \"is_array_file\": false}                          # true when the input is a\n" +
		"                                                      # file-list (array of files)\n" +
		"    Single output variable ``text``: a string when ``is_array_file`` is false,\n" +
		"    an array of strings (one per file) when it is true. ``variable_selector``\n" +
		"    MUST point at a ``start`` variable declared with type \"file\" / \"file-list\"\n" +
		"    (or ``sys.files`` in Advanced-Chat mode). That start variable MUST set a\n" +
		"    non-empty ``allowed_file_types`` (use [\"document\"] for document text).",
	"variable-aggregator": "- variable-aggregator  (merge mutually-exclusive branches into one output):\n" +
		"    {\"output_type\": \"string\",        # VarType of the merged value — one of\n" +
		"                                     # string | number | object | array[string] |\n" +
		"                                     # array[number] | array[object] | file |\n" +
		"                                     # array[file] | any. Match the branch vars.\n" +
		"     \"variables\": [[\"<branchA-node>\", \"<var>\"],\n" +
		"                   [\"<branchB-node>\", \"<var>\"]]}\n" +
		"    Output variable: ``output`` (the first branch that actually ran). Place it\n" +
		"    after an ``if-else`` / ``question-classifier`` to rejoin paths before the\n" +
		"    ``end`` / ``answer`` node. Each entry of ``variables`` is a value_selector\n" +
		"    array, NOT a placeholder string.",
	"list-operator": "- list-operator  (filter / sort / slice an array variable):\n" +
		"    {\"variable\": [\"<src>\", \"<array-var>\"],\n" +
		"     \"filter_by\": {\"enabled\": false, \"conditions\": []},\n" +
		"     \"extract_by\": {\"enabled\": false, \"serial\": \"1\"},\n" +
		"     \"order_by\": {\"enabled\": false, \"key\": \"\", \"value\": \"asc\"},\n" +
		"     \"limit\": {\"enabled\": false, \"size\": 10}}\n" +
		"    ``limit.size`` is an integer CONSTANT, never a variable selector or a\n" +
		"    ``{{#node.variable#}}`` template. Preserve a user-requested fixed maximum\n" +
		"    as that integer. For a runtime-dependent limit, use a supported dynamic\n" +
		"    implementation (for example, a Code node reading the array and numeric\n" +
		"    limit); do not put a template in ``limit.size`` or guess a fixed value.\n" +
		"    Enable only the sub-features you need. Each ``filter_by`` condition has the\n" +
		"    fields key / comparison_operator / value, and comparison_operator MUST be\n" +
		"    exactly one of these 16 (verbatim strings — a filter takes FEWER operators\n" +
		"    than an if-else, and anything outside this list is refused when the\n" +
		"    workflow starts): \"contains\", \"not contains\", \"start with\", \"end with\",\n" +
		"    \"is\", \"is not\", \"in\", \"not in\", \"empty\", \"not empty\", \"=\", \"≠\", \"<\", \">\",\n" +
		"    \"≥\", \"≤\". The number comparisons are ALWAYS the unicode forms\n" +
		"    \"≥\" / \"≤\" / \"≠\", never \">=\" / \"<=\" / \"!=\".\n" +
		"    Outputs: ``result`` (the processed array), ``first_record``,\n" +
		"    ``last_record``.",
	"assigner": "- assigner  (write to an existing conversation / loop variable):\n" +
		"    {\"version\": \"2\",\n" +
		"     \"items\": [{\"variable_selector\": [\"<target-node>\", \"<target-var>\"],\n" +
		"                \"input_type\": \"variable\",\n" +
		"                \"operation\": \"over-write\",\n" +
		"                \"value\": [\"<source-node>\", \"<source-var>\"]}]}\n" +
		"    ``input_type`` is \"variable\" (value is a selector) or \"constant\".\n" +
		"    Operations: over-write | clear | append | extend | set | += | -= | *= |\n" +
		"    /= | remove-first | remove-last.",
	"human-input": "- human-input  (pause for a person; use webapp delivery by default):\n" +
		"    {\"delivery_methods\": [{\"type\": \"webapp\", \"enabled\": true}],\n" +
		"     \"form_content\": \"<short review / approval instructions>\",\n" +
		"     \"inputs\": [{\"type\": \"paragraph\", \"output_variable_name\": \"comment\",\n" +
		"                 \"default\": {\"type\": \"constant\", \"selector\": [], \"value\": \"\"}}],\n" +
		"     \"user_actions\": [{\"id\": \"approve\", \"title\": \"Approve\",\n" +
		"                       \"button_style\": \"primary\"}],\n" +
		"     \"timeout\": 3, \"timeout_unit\": \"day\"}\n" +
		"    Omit ``delivery_methods[].id`` to use the native UUID default. An explicit\n" +
		"    delivery id must be a valid UUID; ``type`` names the channel. User-action\n" +
		"    ids are separate identifiers and must keep their planned edge handles.\n" +
		"    Each ``inputs[].output_variable_name`` is an output variable. Outgoing\n" +
		"    edges use the matching user-action id as ``sourceHandle``.\n" +
		"    HANDLE CONTRACT: the normalized plan's ``edges`` already name this node's\n" +
		"    outgoing ``source_handle`` values. Each ``user_actions[].id`` MUST be\n" +
		"    exactly one of those planned ``source_handle`` values, one action per\n" +
		"    planned handle. The timeout arm is implicit: its handle is always\n" +
		"    \"__timeout\" and it must never be declared as a user action.",
	"iteration": "- iteration:\n" +
		"    {\"iterator_selector\": [\"<src>\", \"<list-var>\"],\n" +
		"     \"output_selector\": [\"<last-child>\", \"<out-var>\"],\n" +
		"     \"is_parallel\": false, \"parallel_nums\": 10,\n" +
		"     \"error_handle_mode\": \"terminated\", \"flatten_output\": true}\n" +
		"    The runner supplies start_node_id, child wrappers, and the synthetic start node.",
	"loop": "- loop:\n" +
		"    {\"loop_variables\": [{\"label\": \"counter\", \"var_type\": \"number\",\n" +
		"                         \"value_type\": \"constant\", \"value\": 0}],\n" +
		"     \"break_conditions\": [{\"id\": \"c1\", \"varType\": \"number\",\n" +
		"                            \"variable_selector\": [\"<loop-id>\", \"counter\"],\n" +
		"                            \"comparison_operator\": \"≥\", \"value\": \"10\"}],\n" +
		"     \"loop_count\": 10, \"logical_operator\": \"and\"}\n" +
		"    Declare the requested mutable state in loop_variables[].label, using exactly\n" +
		"    the plan's declared names, not a name/variable key or an outputs mapping.\n" +
		"    Each entry requires label, var_type, value_type and value. A constant value\n" +
		"    is literal; value_type \"variable\" takes a source selector [\"<src>\", \"<var>\"].\n" +
		"    Loop state is referenceable inside AND after the container as\n" +
		"    [\"<loop-id>\", \"<label>\"]; assigner children update that same selector.\n" +
		"    Use input_type \"constant\", operation \"+=\", value 1 to increment it.\n" +
		"    Conditions compare the declared Loop state; a variable RHS uses a template\n" +
		"    such as \"{{#<start-id>.limit#}}\". Numeric operators are ≥ / ≤ / ≠, not >= / <= / !=.\n" +
		"    loop_count is the fixed maximum; Loop also publishes loop_round.\n" +
		"    The runner supplies start_node_id, child wrappers, and the synthetic start node.",
}
