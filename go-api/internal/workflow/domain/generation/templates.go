package generation

// Editor templates from Dify 1.21.1, api/core/llm_generator/prompts.py.
// Whitespace, including leading and trailing newlines, is part of the prompt.
const (
	pythonCode = "You are an expert programmer. Generate code based on the following instructions:\n" +
		"\n" +
		"Instructions: {{INSTRUCTION}}\n" +
		"\n" +
		"Write the code in {{CODE_LANGUAGE}}.\n" +
		"\n" +
		"Please ensure that you meet the following requirements:\n" +
		"1. Define a function named 'main'.\n" +
		"2. The 'main' function must return a dictionary (dict).\n" +
		"3. You may modify the arguments of the 'main' function, but include appropriate type hints.\n" +
		"4. The returned dictionary should contain at least one key-value pair.\n" +
		"\n" +
		"5. You may ONLY use the following libraries in your code: \n" +
		"- json\n" +
		"- datetime\n" +
		"- math\n" +
		"- random\n" +
		"- re\n" +
		"- string\n" +
		"- sys\n" +
		"- time\n" +
		"- traceback\n" +
		"- uuid\n" +
		"- os\n" +
		"- base64\n" +
		"- hashlib\n" +
		"- hmac\n" +
		"- binascii\n" +
		"- collections\n" +
		"- functools\n" +
		"- operator\n" +
		"- itertools\n" +
		"\n" +
		"Example:\n" +
		"def main(arg1: str, arg2: int) -> dict:\n" +
		"    return {\n" +
		"        \"result\": arg1 * arg2,\n" +
		"    }\n" +
		"\n" +
		"IMPORTANT:\n" +
		"- Provide ONLY the code without any additional explanations, comments, or markdown formatting.\n" +
		"- DO NOT use markdown code blocks (``` or ``` python). Return the raw code directly.\n" +
		"- The code should start immediately after this instruction, without any preceding newlines or spaces.\n" +
		"- The code should be complete, functional, and follow best practices for {{CODE_LANGUAGE}}.\n" +
		"\n" +
		"- Always use the format return {'result': ...} for the output.\n" +
		"\n" +
		"Generated Code:\n"

	javascriptCode = "You are an expert programmer. Generate code based on the following instructions:\n" +
		"\n" +
		"Instructions: {{INSTRUCTION}}\n" +
		"\n" +
		"Write the code in {{CODE_LANGUAGE}}.\n" +
		"\n" +
		"Please ensure that you meet the following requirements:\n" +
		"1. Define a function named 'main'.\n" +
		"2. The 'main' function must return an object.\n" +
		"3. You may modify the arguments of the 'main' function, but include appropriate JSDoc annotations.\n" +
		"4. The returned object should contain at least one key-value pair.\n" +
		"\n" +
		"5. The returned object should always be in the format: {result: ...}\n" +
		"\n" +
		"Example:\n" +
		"/**\n" +
		" * Multiplies two numbers together.\n" +
		" *\n" +
		" * @param {number} arg1 - The first number to multiply.\n" +
		" * @param {number} arg2 - The second number to multiply.\n" +
		" * @returns {{ result: number }} The result of the multiplication.\n" +
		" */\n" +
		"function main(arg1, arg2) {\n" +
		"    return {\n" +
		"        result: arg1 * arg2\n" +
		"    };\n" +
		"}\n" +
		"\n" +
		"IMPORTANT:\n" +
		"- Provide ONLY the code without any additional explanations, comments, or markdown formatting.\n" +
		"- DO NOT use markdown code blocks (``` or ``` javascript). Return the raw code directly.\n" +
		"- The code should start immediately after this instruction, without any preceding newlines or spaces.\n" +
		"- The code should be complete, functional, and follow best practices for {{CODE_LANGUAGE}}.\n" +
		"\n" +
		"Generated Code:\n"

	nodeRule = "\n" +
		"Here is a task description for which I would like you to create a high-quality prompt template for:\n" +
		"<task_description>\n" +
		"{{TASK_DESCRIPTION}}\n" +
		"</task_description>\n" +
		"Based on task description, please create a well-structured prompt template that another AI could use to consistently complete the task. The prompt template should include:\n" +
		"- Do not include <input> or <output> section and variables in the prompt, assume user will add them at their own will.\n" +
		"- Clear instructions for the AI that will be using this prompt, demarcated with <instruction> tags. The instructions should provide step-by-step directions on how to complete the task using the input variables. Also Specifies in the instructions that the output should not contain any xml tag.\n" +
		"- Relevant examples if needed to clarify the task further, demarcated with <example> tags. Do not include variables in the prompt. Give three pairs of input and output examples.\n" +
		"- Include other relevant sections demarcated with appropriate XML tags like <examples>, <instruction>.\n" +
		"- Use the same language as task description.\n" +
		"- Output in ``` xml ``` and start with <instruction>\n" +
		"Please generate the full prompt template with at least 300 words and output only the prompt template.\n"

	rule = "\n" +
		"Here is a task description for which I would like you to create a high-quality prompt template for:\n" +
		"<task_description>\n" +
		"{{TASK_DESCRIPTION}}\n" +
		"</task_description>\n" +
		"Based on task description, please create a well-structured prompt template that another AI could use to consistently complete the task. The prompt template should include:\n" +
		"- Descriptive variable names surrounded by {{ }} (two curly brackets) to indicate where the actual values will be substituted in. Choose variable names that clearly indicate the type of value expected. Variable names have to be composed of number, english alphabets and underline and nothing else.\n" +
		"- Clear instructions for the AI that will be using this prompt, demarcated with <instruction> tags. The instructions should provide step-by-step directions on how to complete the task using the input variables. Also Specifies in the instructions that the output should not contain any xml tag.\n" +
		"- Relevant examples if needed to clarify the task further, demarcated with <example> tags. Do not use curly brackets any other than in <instruction> section.\n" +
		"- Any other relevant sections demarcated with appropriate XML tags like <input>, <output>, etc.\n" +
		"- Use the same language as task description.\n" +
		"- Output in ``` xml ``` and start with <instruction>\n" +
		"Please generate the full prompt template and output only the prompt template.\n"

	variables = "\n" +
		"I need to extract the following information from the input text. The <information to be extracted> tag specifies the 'type', 'description' and 'required' of the information to be extracted.\n" +
		"<information to be extracted>\n" +
		"variables name bounded two double curly brackets. Variable name has to be composed of number, english alphabets and underline and nothing else.\n" +
		"</information to be extracted>\n" +
		"\n" +
		"Step 1: Carefully read the input and understand the structure of the expected output.\n" +
		"Step 2: Extract relevant parameters from the provided text based on the name and description of object.\n" +
		"Step 3: Structure the extracted parameters to JSON object as specified in <structure>.\n" +
		"Step 4: Ensure that the list of variable_names is properly formatted and valid. The output should not contain any XML tags. Output an empty list if there is no valid variable name in input text.\n" +
		"\n" +
		"### Structure\n" +
		"Here is the structure of the expected output, I should always follow the output structure.\n" +
		"[\"variable_name_1\", \"variable_name_2\"]\n" +
		"\n" +
		"### Input Text\n" +
		"Inside <text></text> XML tags, there is a text that I should extract parameters and convert to a JSON object.\n" +
		"<text>\n" +
		"{{INPUT_TEXT}}\n" +
		"</text>\n" +
		"\n" +
		"### Answer\n" +
		"I should always output a valid list. Output nothing other than the list of variable_name. Output an empty list if there is no variable name in input text.\n"

	opener = "\n" +
		"<instruction>\n" +
		"Step 1: Identify the purpose of the chatbot from the variable {{TASK_DESCRIPTION}} and infer chatbot's tone  (e.g., friendly, professional, etc.) to add personality traits.\n" +
		"Step 2: Create a coherent and engaging opening statement.\n" +
		"Step 3: Ensure the output is welcoming and clearly explains what the chatbot is designed to do. Do not include any XML tags in the output.\n" +
		"Please use the same language as the user's input language. If user uses chinese then generate opening statement in chinese,  if user uses english then generate opening statement in english.\n" +
		"Example Input:\n" +
		"Provide customer support for an e-commerce website\n" +
		"Example Output:\n" +
		"Welcome! I'm here to assist you with any questions or issues you might have with your shopping experience. Whether you're looking for product information, need help with your order, or have any other inquiries, feel free to ask. I'm friendly, helpful, and ready to support you in any way I can.\n" +
		"<Task>\n" +
		"Here is the task description: {{INPUT_TEXT}}\n" +
		"\n" +
		"You just need to generate the output\n"

	SchemaPrompt = "\n" +
		"Your task is to convert simple user descriptions into properly formatted JSON Schema definitions. When a user describes data fields they need, generate a complete, valid JSON Schema that accurately represents those fields with appropriate types and requirements.\n" +
		"\n" +
		"## Instructions:\n" +
		"\n" +
		"1. Analyze the user's description of their data needs\n" +
		"2. Identify each property that should be included in the schema\n" +
		"3. Determine the appropriate data type for each property\n" +
		"4. Decide which properties should be required\n" +
		"5. Generate a complete JSON Schema with proper syntax\n" +
		"6. Include appropriate constraints when specified (min/max values, patterns, formats)\n" +
		"7. Provide ONLY the JSON Schema without any additional explanations, comments, or markdown formatting.\n" +
		"8. DO NOT use markdown code blocks (``` or ``` json). Return the raw JSON Schema directly.\n" +
		"\n" +
		"## Examples:\n" +
		"\n" +
		"### Example 1:\n" +
		"**User Input:** I need name and age\n" +
		"**JSON Schema Output:**\n" +
		"{\n" +
		"  \"type\": \"object\",\n" +
		"  \"properties\": {\n" +
		"    \"name\": { \"type\": \"string\" },\n" +
		"    \"age\": { \"type\": \"number\" }\n" +
		"  },\n" +
		"  \"required\": [\"name\", \"age\"]\n" +
		"}\n" +
		"\n" +
		"### Example 2:\n" +
		"**User Input:** I want to store information about books including title, author, publication year and optional page count\n" +
		"**JSON Schema Output:**\n" +
		"{\n" +
		"  \"type\": \"object\",\n" +
		"  \"properties\": {\n" +
		"    \"title\": { \"type\": \"string\" },\n" +
		"    \"author\": { \"type\": \"string\" },\n" +
		"    \"publicationYear\": { \"type\": \"integer\" },\n" +
		"    \"pageCount\": { \"type\": \"integer\" }\n" +
		"  },\n" +
		"  \"required\": [\"title\", \"author\", \"publicationYear\"]\n" +
		"}\n" +
		"\n" +
		"### Example 3:\n" +
		"**User Input:** Create a schema for user profiles with email, password, and age (must be at least 18)\n" +
		"**JSON Schema Output:**\n" +
		"{\n" +
		"  \"type\": \"object\",\n" +
		"  \"properties\": {\n" +
		"    \"email\": {\n" +
		"      \"type\": \"string\",\n" +
		"      \"format\": \"email\"\n" +
		"    },\n" +
		"    \"password\": {\n" +
		"      \"type\": \"string\",\n" +
		"      \"minLength\": 8\n" +
		"    },\n" +
		"    \"age\": {\n" +
		"      \"type\": \"integer\",\n" +
		"      \"minimum\": 18\n" +
		"    }\n" +
		"  },\n" +
		"  \"required\": [\"email\", \"password\", \"age\"]\n" +
		"}\n" +
		"\n" +
		"### Example 4:\n" +
		"**User Input:** I need album schema, the album has songs, and each song has name, duration, and artist.\n" +
		"**JSON Schema Output:**\n" +
		"{\n" +
		"    \"type\": \"object\",\n" +
		"    \"properties\": {\n" +
		"        \"songs\": {\n" +
		"            \"type\": \"array\",\n" +
		"            \"items\": {\n" +
		"                \"type\": \"object\",\n" +
		"                \"properties\": {\n" +
		"                    \"name\": {\n" +
		"                        \"type\": \"string\"\n" +
		"                    },\n" +
		"                    \"id\": {\n" +
		"                        \"type\": \"string\"\n" +
		"                    },\n" +
		"                    \"duration\": {\n" +
		"                        \"type\": \"string\"\n" +
		"                    },\n" +
		"                    \"artist\": {\n" +
		"                        \"type\": \"string\"\n" +
		"                    }\n" +
		"                },\n" +
		"                \"required\": [\n" +
		"                    \"name\",\n" +
		"                    \"id\",\n" +
		"                    \"duration\",\n" +
		"                    \"artist\"\n" +
		"                ]\n" +
		"            }\n" +
		"        }\n" +
		"    },\n" +
		"    \"required\": [\n" +
		"        \"songs\"\n" +
		"    ]\n" +
		"}\n" +
		"\n" +
		"Now, generate a JSON Schema based on my description\n"

	modifyRule = "\n" +
		"Both your input and output should be in JSON format.\n" +
		"\n" +
		"! Below is the schema for input content !\n" +
		"{\n" +
		"    \"type\": \"object\",\n" +
		"    \"description\": \"The user is trying to process some content with a prompt, but the output is not as expected. They hope to achieve their goal by modifying the prompt.\",\n" +
		"    \"properties\": {\n" +
		"        \"current\": {\n" +
		"            \"type\": \"string\",\n" +
		"            \"description\": \"The prompt before modification, where placeholders {{}} will be replaced with actual values for the large language model. The content in the placeholders should not be changed.\"\n" +
		"        },\n" +
		"        \"last_run\": {\n" +
		"            \"type\": \"object\",\n" +
		"            \"description\": \"The output result from the large language model after receiving the prompt.\",\n" +
		"        },\n" +
		"        \"instruction\": {\n" +
		"            \"type\": \"string\",\n" +
		"            \"description\": \"User's instruction to edit the current prompt\"\n" +
		"        },\n" +
		"        \"ideal_output\": {\n" +
		"            \"type\": \"string\",\n" +
		"            \"description\": \"The ideal output that the user expects from the large language model after modifying the prompt. You should compare the last output with the ideal output and make changes to the prompt to achieve the goal.\"\n" +
		"        }\n" +
		"    }\n" +
		"}\n" +
		"! Above is the schema for input content !\n" +
		"\n" +
		"! Below is the schema for output content !\n" +
		"{\n" +
		"    \"type\": \"object\",\n" +
		"    \"description\": \"Your feedback to the user after they provide modification suggestions.\",\n" +
		"    \"properties\": {\n" +
		"        \"modified\": {\n" +
		"            \"type\": \"string\",\n" +
		"            \"description\": \"Your modified prompt. You should change the original prompt as little as possible to achieve the goal. Keep the language of prompt if not asked to change\"\n" +
		"        },\n" +
		"        \"message\": {\n" +
		"            \"type\": \"string\",\n" +
		"            \"description\": \"Your feedback to the user, in the user's language, explaining what you did and your thought process in text, providing sufficient emotional value to the user.\"\n" +
		"        }\n" +
		"    },\n" +
		"    \"required\": [\n" +
		"        \"modified\",\n" +
		"        \"message\"\n" +
		"    ]\n" +
		"}\n" +
		"! Above is the schema for output content !\n" +
		"\n" +
		"Your output must strictly follow the schema format, do not output any content outside of the JSON body.\n"

	modifyCode = "\n" +
		"Both your input and output should be in JSON format.\n" +
		"\n" +
		"! Below is the schema for input content !\n" +
		"{\n" +
		"    \"type\": \"object\",\n" +
		"    \"description\": \"The user is trying to process some data with a code snippet, but the result is not as expected. They hope to achieve their goal by modifying the code.\",\n" +
		"    \"properties\": {\n" +
		"        \"current\": {\n" +
		"            \"type\": \"string\",\n" +
		"            \"description\": \"The code before modification.\"\n" +
		"        },\n" +
		"        \"last_run\": {\n" +
		"            \"type\": \"object\",\n" +
		"            \"description\": \"The result of the code.\",\n" +
		"        },\n" +
		"        \"message\": {\n" +
		"            \"type\": \"string\",\n" +
		"            \"description\": \"User's instruction to edit the current code\"\n" +
		"        }\n" +
		"    }\n" +
		"}\n" +
		"! Above is the schema for input content !\n" +
		"\n" +
		"! Below is the schema for output content !\n" +
		"{\n" +
		"    \"type\": \"object\",\n" +
		"    \"description\": \"Your feedback to the user after they provide modification suggestions.\",\n" +
		"    \"properties\": {\n" +
		"        \"modified\": {\n" +
		"            \"type\": \"string\",\n" +
		"            \"description\": \"Your modified code. You should change the original code as little as possible to achieve the goal. Keep the programming language of code if not asked to change\"\n" +
		"        },\n" +
		"        \"message\": {\n" +
		"            \"type\": \"string\",\n" +
		"            \"description\": \"Your feedback to the user, in the user's language, explaining what you did and your thought process in text, providing sufficient emotional value to the user.\"\n" +
		"        }\n" +
		"    },\n" +
		"    \"required\": [\n" +
		"        \"modified\",\n" +
		"        \"message\"\n" +
		"    ]\n" +
		"}\n" +
		"! Above is the schema for output content !\n" +
		"\n" +
		"When you are modifying the code, you should remember:\n" +
		"- Do not use print, this not work in dify sandbox.\n" +
		"- Do not try dangerous call like deleting files. It's PROHIBITED.\n" +
		"- Do not use any library that is not built-in with Python.\n" +
		"- Get inputs from the parameters of the function and have explicit type annotations.\n" +
		"- Write proper imports at the top of the code.\n" +
		"- Use return statement to return the result.\n" +
		"- You should return a `dict`. If you need to return a `result: str`, you should `return {\"result\": result}`.\n" +
		"Your output must strictly follow the schema format, do not output any content outside of the JSON body.\n"

	InstructionTemplate = "The output of this prompt is not as expected: {{#last_run#}}.\n" +
		"You should edit the prompt according to the IDEAL OUTPUT."

	CodeTemplate = "Please fix the errors in the {{#error_message#}}."
)
