-- Run after the previous document consumers have stopped and before
-- starting go-worker. This adopts pending database work, not broker messages.
-- Apply as a single transaction, including the adoption lock.
SELECT pg_advisory_xact_lock(hashtext('dify-go-resume-knowledge'));

-- A legacy worker could advance the document before storing any segments.
-- Re-read the source only in that case. Leave staged edits intact.
UPDATE documents d SET indexing_status='waiting'
FROM datasets k
WHERE k.id=d.dataset_id AND k.tenant_id=d.tenant_id AND k.provider='vendor'
 AND coalesce(k.runtime_mode,'general')='general' AND d.indexing_status='indexing'
 AND NOT d.archived AND d.enabled AND NOT coalesce(d.is_paused,false)
 AND d.data_source_type IN ('upload_file','notion_import','website_crawl')
 AND NOT EXISTS (SELECT FROM document_segments s WHERE s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id
   AND s.document_id=d.id AND s.status IN ('completed','indexing','waiting'))
 AND NOT EXISTS (SELECT FROM go_knowledge_jobs j WHERE j.tenant_id=d.tenant_id AND j.dataset_id=d.dataset_id
   AND j.document_id=d.id AND j.completed_at IS NULL);

INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,document_id,kind,details)
SELECT d.tenant_id,d.dataset_id,d.id,'ingest',jsonb_build_object('actor',d.created_by)
FROM documents d JOIN datasets k ON k.id=d.dataset_id AND k.tenant_id=d.tenant_id
WHERE k.provider='vendor' AND coalesce(k.runtime_mode,'general')='general'
 AND d.enabled AND NOT d.archived AND NOT coalesce(d.is_paused,false)
 AND d.data_source_type IN ('upload_file','notion_import','website_crawl')
 AND d.indexing_status IN ('waiting','parsing','cleaning','splitting','indexing')
 AND NOT EXISTS (SELECT FROM go_knowledge_jobs j WHERE j.tenant_id=d.tenant_id AND j.dataset_id=d.dataset_id
   AND j.document_id=d.id AND j.completed_at IS NULL)
ORDER BY d.created_at,d.id;

INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,document_id,kind,details)
SELECT d.tenant_id,d.dataset_id,d.id,'summary',
 jsonb_build_object('actor',d.created_by,'segments',jsonb_agg(DISTINCT s.id))
FROM documents d JOIN datasets k ON k.id=d.dataset_id AND k.tenant_id=d.tenant_id
JOIN document_segments s ON s.document_id=d.id AND s.dataset_id=d.dataset_id AND s.tenant_id=d.tenant_id
JOIN document_segment_summaries h ON h.dataset_id=d.dataset_id AND h.document_id=d.id AND h.chunk_id=s.id
WHERE k.provider='vendor' AND coalesce(k.runtime_mode,'general')='general' AND k.indexing_technique='high_quality'
 AND k.summary_index_setting->>'enable'='true' AND d.need_summary AND d.doc_form<>'qa_model'
 AND d.enabled AND NOT d.archived AND NOT coalesce(d.is_paused,false) AND d.indexing_status='completed'
 AND s.enabled AND s.status='completed' AND h.enabled AND h.status IN ('generating','not_started')
 AND NOT EXISTS (SELECT FROM go_knowledge_jobs j WHERE j.tenant_id=d.tenant_id AND j.dataset_id=d.dataset_id
   AND j.document_id=d.id AND j.completed_at IS NULL)
GROUP BY d.tenant_id,d.dataset_id,d.id,d.created_by;
